package igmpproxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	// Linux <linux/mroute.h> constants
	mrtBase      = 200
	mrtInit      = mrtBase + 0
	mrtDone      = mrtBase + 1
	mrtAddVif    = mrtBase + 2
	mrtDelVif    = mrtBase + 3
	mrtAddMfc    = mrtBase + 4
	mrtDelMfc    = mrtBase + 5
	viffUseIndex = 0x8

	igmpMsgNoCache  = 1
	igmpMsgWrongVif = 2

	igmpTypeQuery      = 0x11
	igmpTypeV1Report   = 0x12
	igmpTypeV2Report   = 0x16
	igmpTypeV2Leave    = 0x17
	igmpTypeV3Report   = 0x22

	v3ModeIsInclude       = 1
	v3ModeIsExclude       = 2
	v3ChangeToIncludeMode = 3
	v3ChangeToExcludeMode = 4
	v3AllowNewSources     = 5
	v3BlockOldSources     = 6

	upstreamVif   = 0
	downstreamVif = 1

	defaultQueryInterval   = 60 * time.Second
	defaultGroupTimeout    = 190 * time.Second
	defaultLeaveGrace      = 3 * time.Second
	defaultIfCheckInterval = 5 * time.Second
)

// Config configures the native IGMP proxy for STB multicast forwarding.
type Config struct {
	Enabled             bool
	UpstreamInterface   string
	DownstreamInterface string
	QuickLeave          bool
	QueryInterval       time.Duration
	GroupTimeout        time.Duration
}

// GroupStatus represents one multicast group currently subscribed by the downstream STB.
type GroupStatus struct {
	Group        string    `json:"group"`
	Sources      []string  `json:"sources,omitempty"`
	JoinedAt     time.Time `json:"joinedAt"`
	LastReportAt time.Time `json:"lastReportAt"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// Status reports live diagnostics for the IGMP proxy.
type Status struct {
	Enabled             bool          `json:"enabled"`
	Running             bool          `json:"running"`
	UpstreamInterface   string        `json:"upstreamInterface"`
	DownstreamInterface string        `json:"downstreamInterface"`
	UpstreamIfIndex     int           `json:"upstreamIfIndex,omitempty"`
	DownstreamIfIndex   int           `json:"downstreamIfIndex,omitempty"`
	QuickLeave          bool          `json:"quickLeave"`
	ActiveGroups        []GroupStatus `json:"activeGroups"`
	QueriesSent         uint64        `json:"queriesSent"`
	ReportsReceived     uint64        `json:"reportsReceived"`
	LeavesReceived      uint64        `json:"leavesReceived"`
	NoCacheUpcalls      uint64        `json:"noCacheUpcalls"`
	MFCRoutesInstalled  uint64        `json:"mfcRoutesInstalled"`
	Reconnects          uint64        `json:"reconnects"`
	LastError           string        `json:"lastError,omitempty"`
}

type vifctl struct {
	Vifi      uint16
	Flags     uint8
	Threshold uint8
	RateLimit uint32
	LclIdx    int32
	RmtAddr   [4]byte
}

type mfcctl struct {
	Origin   [4]byte
	McastGrp [4]byte
	Parent   uint16
	TTLs     [32]uint8
	_        [2]byte
	PktCnt   uint32
	ByteCnt  uint32
	WrongIf  uint32
	Expire   int32
}

type groupState struct {
	group      [4]byte
	joinedAt   time.Time
	lastReport time.Time
	expiresAt  time.Time
	sources    map[[4]byte]time.Time
}

// Proxy implements a Linux kernel multicast-routing IGMPv1/v2/v3 proxy.
type Proxy struct {
	cfg Config

	mu          sync.Mutex
	running     bool
	cancel      context.CancelFunc
	done        chan struct{}
	mrtFD       int
	joinFD      int
	queryFD     int
	upstreamIdx int
	downIdx     int
	downIP      [4]byte
	groups      map[[4]byte]*groupState
	lastError   string

	queriesSent     atomic.Uint64
	reportsReceived atomic.Uint64
	leavesReceived  atomic.Uint64
	noCacheUpcalls  atomic.Uint64
	mfcInstalled    atomic.Uint64
	reconnects      atomic.Uint64
}

// New creates a new IGMP proxy instance.
func New(cfg Config) *Proxy {
	if cfg.QueryInterval <= 0 {
		cfg.QueryInterval = defaultQueryInterval
	}
	if cfg.GroupTimeout <= 0 {
		cfg.GroupTimeout = defaultGroupTimeout
	}
	return &Proxy{
		cfg:    cfg,
		mrtFD:  -1,
		joinFD: -1,
		queryFD: -1,
		groups: make(map[[4]byte]*groupState),
	}
}

// Start launches the IGMP proxy loop in the background.
func (p *Proxy) Start(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running {
		return nil
	}
	if !p.cfg.Enabled {
		return nil
	}
	if p.cfg.UpstreamInterface == "" || p.cfg.DownstreamInterface == "" {
		err := fmt.Errorf("igmp proxy requires both upstream and downstream interfaces")
		p.lastError = err.Error()
		return err
	}

	if err := p.initSocketsLocked(); err != nil {
		p.lastError = err.Error()
		p.closeSocketsLocked()
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	p.done = make(chan struct{})
	p.running = true
	p.lastError = ""

	go p.run(runCtx)
	log.Printf("igmpproxy started: upstream=%s(%d) downstream=%s(%d) quickleave=%v",
		p.cfg.UpstreamInterface, p.upstreamIdx, p.cfg.DownstreamInterface, p.downIdx, p.cfg.QuickLeave)
	return nil
}

// Stop terminates the IGMP proxy and tears down kernel multicast routes cleanly.
func (p *Proxy) Stop() {
	p.mu.Lock()
	cancel := p.cancel
	done := p.done
	p.cancel = nil
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Status returns a snapshot of the IGMP proxy state.
func (p *Proxy) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()

	active := make([]GroupStatus, 0, len(p.groups))
	for _, g := range p.groups {
		sources := make([]string, 0, len(g.sources))
		for src := range g.sources {
			sources = append(sources, ipv4String(src))
		}
		active = append(active, GroupStatus{
			Group:        ipv4String(g.group),
			Sources:      sources,
			JoinedAt:     g.joinedAt,
			LastReportAt: g.lastReport,
			ExpiresAt:    g.expiresAt,
		})
	}

	return Status{
		Enabled:             p.cfg.Enabled,
		Running:             p.running,
		UpstreamInterface:   p.cfg.UpstreamInterface,
		DownstreamInterface: p.cfg.DownstreamInterface,
		UpstreamIfIndex:     p.upstreamIdx,
		DownstreamIfIndex:   p.downIdx,
		QuickLeave:          p.cfg.QuickLeave,
		ActiveGroups:        active,
		QueriesSent:         p.queriesSent.Load(),
		ReportsReceived:     p.reportsReceived.Load(),
		LeavesReceived:      p.leavesReceived.Load(),
		NoCacheUpcalls:      p.noCacheUpcalls.Load(),
		MFCRoutesInstalled:  p.mfcInstalled.Load(),
		Reconnects:          p.reconnects.Load(),
		LastError:           p.lastError,
	}
}

func (p *Proxy) initSocketsLocked() error {
	upIface, err := net.InterfaceByName(p.cfg.UpstreamInterface)
	if err != nil {
		return fmt.Errorf("upstream interface %q: %w", p.cfg.UpstreamInterface, err)
	}
	downIface, err := net.InterfaceByName(p.cfg.DownstreamInterface)
	if err != nil {
		return fmt.Errorf("downstream interface %q: %w", p.cfg.DownstreamInterface, err)
	}
	downIP, err := interfaceIPv4(downIface)
	if err != nil {
		return fmt.Errorf("downstream interface %q ipv4: %w", p.cfg.DownstreamInterface, err)
	}

	mrtFD, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_IGMP)
	if err != nil {
		return fmt.Errorf("open igmp raw socket: %w", err)
	}
	p.mrtFD = mrtFD

	if err := syscall.SetsockoptInt(mrtFD, syscall.IPPROTO_IP, syscall.IP_PKTINFO, 1); err != nil {
		return fmt.Errorf("enable IP_PKTINFO: %w", err)
	}
	if err := syscall.SetsockoptInt(mrtFD, syscall.IPPROTO_IP, mrtInit, 1); err != nil {
		return fmt.Errorf("MRT_INIT failed (is another igmpproxy running?): %w", err)
	}

	// Dedicated socket for joining/leaving upstream multicast groups so our
	// memberships stay independent of multicast-relay's own HTTP stream readers.
	joinFD, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return fmt.Errorf("open upstream membership socket: %w", err)
	}
	p.joinFD = joinFD

	// Raw socket with IP_HDRINCL for sending RFC 2236 IGMPv2 queries with Router Alert option.
	queryFD, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_RAW, syscall.IPPROTO_IGMP)
	if err != nil {
		return fmt.Errorf("open query socket: %w", err)
	}
	p.queryFD = queryFD
	if err := syscall.SetsockoptInt(queryFD, syscall.IPPROTO_IP, syscall.IP_HDRINCL, 1); err != nil {
		return fmt.Errorf("enable IP_HDRINCL: %w", err)
	}
	_ = syscall.SetsockoptString(queryFD, syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, p.cfg.DownstreamInterface)

	p.upstreamIdx = upIface.Index
	p.downIdx = downIface.Index
	p.downIP = downIP

	if err := p.addVifLocked(upstreamVif, p.upstreamIdx); err != nil {
		return fmt.Errorf("add upstream vif %s: %w", p.cfg.UpstreamInterface, err)
	}
	if err := p.addVifLocked(downstreamVif, p.downIdx); err != nil {
		return fmt.Errorf("add downstream vif %s: %w", p.cfg.DownstreamInterface, err)
	}

	// Join all-routers (224.0.0.2) and IGMPv3 all-routers (224.0.0.22) on downstream
	// so the kernel delivers STB reports and leaves even if NIC isn't promiscuous.
	_ = p.membershipOp(p.mrtFD, syscall.IP_ADD_MEMBERSHIP, [4]byte{224, 0, 0, 2}, p.downIdx)
	_ = p.membershipOp(p.mrtFD, syscall.IP_ADD_MEMBERSHIP, [4]byte{224, 0, 0, 22}, p.downIdx)

	return nil
}

func (p *Proxy) closeSocketsLocked() {
	if p.mrtFD >= 0 {
		for _, g := range p.groups {
			for src := range g.sources {
				_ = p.delMFCLocked(src, g.group)
			}
		}
		_ = p.delVifLocked(downstreamVif)
		_ = p.delVifLocked(upstreamVif)
		_ = syscall.SetsockoptInt(p.mrtFD, syscall.IPPROTO_IP, mrtDone, 1)
		_ = syscall.Close(p.mrtFD)
		p.mrtFD = -1
	}
	if p.joinFD >= 0 {
		for _, g := range p.groups {
			_ = p.membershipOp(p.joinFD, syscall.IP_DROP_MEMBERSHIP, g.group, p.upstreamIdx)
		}
		_ = syscall.Close(p.joinFD)
		p.joinFD = -1
	}
	if p.queryFD >= 0 {
		_ = syscall.Close(p.queryFD)
		p.queryFD = -1
	}
	p.groups = make(map[[4]byte]*groupState)
}

func (p *Proxy) run(ctx context.Context) {
	defer func() {
		p.mu.Lock()
		p.closeSocketsLocked()
		p.running = false
		if p.done != nil {
			close(p.done)
		}
		p.mu.Unlock()
		log.Printf("igmpproxy stopped")
	}()

	// Send initial general query so any already-booted STB reports its active channel immediately.
	p.sendQuery([4]byte{224, 0, 0, 1}, [4]byte{0, 0, 0, 0}, 50)

	go p.maintenanceLoop(ctx)

	buf := make([]byte, 4096)
	oob := make([]byte, 512)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		p.mu.Lock()
		fd := p.mrtFD
		p.mu.Unlock()
		if fd < 0 {
			return
		}

		tv := syscall.Timeval{Sec: 1, Usec: 0}
		_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)

		n, oobn, _, _, err := syscall.Recvmsg(fd, buf, oob, 0)
		if err != nil {
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			p.setError(fmt.Errorf("igmp recvmsg: %w", err))
			time.Sleep(500 * time.Millisecond)
			continue
		}
		if n < 20 {
			continue
		}

		if buf[9] == 0 {
			p.handleKernelUpcall(buf[:n])
			continue
		}

		ifIndex := extractPktInfoIfIndex(oob[:oobn])
		p.handleIGMPPacket(ifIndex, buf[:n])
	}
}

func (p *Proxy) maintenanceLoop(ctx context.Context) {
	queryTicker := time.NewTicker(p.cfg.QueryInterval)
	expireTicker := time.NewTicker(2 * time.Second)
	ifCheckTicker := time.NewTicker(defaultIfCheckInterval)
	defer queryTicker.Stop()
	defer expireTicker.Stop()
	defer ifCheckTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-queryTicker.C:
			p.sendQuery([4]byte{224, 0, 0, 1}, [4]byte{0, 0, 0, 0}, 100)
		case <-expireTicker.C:
			p.expireGroups()
		case <-ifCheckTicker.C:
			p.checkInterfaceChanges()
		}
	}
}

func (p *Proxy) checkInterfaceChanges() {
	upIface, err := net.InterfaceByName(p.cfg.UpstreamInterface)
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.running || p.mrtFD < 0 {
		return
	}
	if upIface.Index == p.upstreamIdx {
		return
	}

	oldIdx := p.upstreamIdx
	log.Printf("igmpproxy: upstream interface %s ifindex changed %d -> %d, rebuilding VIF and subscriptions",
		p.cfg.UpstreamInterface, oldIdx, upIface.Index)

	// Clean up old MFC routes & VIF before adding the new upstream VIF.
	for _, g := range p.groups {
		for src := range g.sources {
			_ = p.delMFCLocked(src, g.group)
		}
		_ = p.membershipOp(p.joinFD, syscall.IP_DROP_MEMBERSHIP, g.group, oldIdx)
	}
	_ = p.delVifLocked(upstreamVif)

	p.upstreamIdx = upIface.Index
	if err := p.addVifLocked(upstreamVif, p.upstreamIdx); err != nil {
		p.lastError = fmt.Sprintf("re-add upstream vif: %v", err)
		return
	}
	for _, g := range p.groups {
		if err := p.membershipOp(p.joinFD, syscall.IP_ADD_MEMBERSHIP, g.group, p.upstreamIdx); err != nil {
			log.Printf("igmpproxy: rejoin %s on new upstream %d: %v", ipv4String(g.group), p.upstreamIdx, err)
		}
		for src := range g.sources {
			_ = p.addMFCLocked(src, g.group)
		}
	}
	p.reconnects.Add(1)
	p.lastError = ""
}

func (p *Proxy) handleKernelUpcall(pkt []byte) {
	if len(pkt) < 20 {
		return
	}
	msgType := pkt[8]
	vif := pkt[10]
	var src, dst [4]byte
	copy(src[:], pkt[12:16])
	copy(dst[:], pkt[16:20])

	if msgType != igmpMsgNoCache {
		return
	}
	p.noCacheUpcalls.Add(1)
	if vif != upstreamVif {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	g, ok := p.groups[dst]
	if !ok {
		return
	}
	if err := p.addMFCLocked(src, dst); err != nil {
		p.lastError = fmt.Sprintf("MRT_ADD_MFC %s->%s: %v", ipv4String(src), ipv4String(dst), err)
		return
	}
	g.sources[src] = time.Now()
	p.mfcInstalled.Add(1)
	log.Printf("igmpproxy: installed kernel multicast route %s -> %s (%s -> %s)",
		ipv4String(src), ipv4String(dst), p.cfg.UpstreamInterface, p.cfg.DownstreamInterface)
}

func (p *Proxy) handleIGMPPacket(ifIndex int, ipPkt []byte) {
	p.mu.Lock()
	downIdx := p.downIdx
	p.mu.Unlock()

	if ifIndex != 0 && ifIndex != downIdx {
		return
	}

	events := parseIGMPPacket(ipPkt)
	for _, ev := range events {
		if !isForwardableMulticast(ev.Group) {
			continue
		}
		if ev.Leave {
			p.leavesReceived.Add(1)
			p.handleLeave(ev.Group)
		} else {
			p.reportsReceived.Add(1)
			p.handleJoin(ev.Group)
		}
	}
}

type igmpEvent struct {
	Group [4]byte
	Leave bool
}

// parseIGMPPacket extracts join/leave events from a raw IPv4 packet carrying IGMP.
func parseIGMPPacket(ipPkt []byte) []igmpEvent {
	if len(ipPkt) < 20 {
		return nil
	}
	ihl := int(ipPkt[0]&0x0f) * 4
	if ihl < 20 || len(ipPkt) < ihl+8 {
		return nil
	}
	igmp := ipPkt[ihl:]
	msgType := igmp[0]

	switch msgType {
	case igmpTypeV1Report, igmpTypeV2Report:
		var group [4]byte
		copy(group[:], igmp[4:8])
		return []igmpEvent{{Group: group, Leave: false}}
	case igmpTypeV2Leave:
		var group [4]byte
		copy(group[:], igmp[4:8])
		return []igmpEvent{{Group: group, Leave: true}}
	case igmpTypeV3Report:
		if len(igmp) < 8 {
			return nil
		}
		numRecords := int(binary.BigEndian.Uint16(igmp[6:8]))
		offset := 8
		events := make([]igmpEvent, 0, numRecords)
		for i := 0; i < numRecords && offset+8 <= len(igmp); i++ {
			recType := igmp[offset]
			auxWords := int(igmp[offset+1])
			numSources := int(binary.BigEndian.Uint16(igmp[offset+2 : offset+4]))
			var group [4]byte
			copy(group[:], igmp[offset+4:offset+8])
			recordLen := 8 + numSources*4 + auxWords*4
			if offset+recordLen > len(igmp) {
				break
			}
			offset += recordLen

			switch recType {
			case v3ModeIsExclude, v3ChangeToExcludeMode, v3AllowNewSources:
				events = append(events, igmpEvent{Group: group, Leave: false})
			case v3ModeIsInclude:
				if numSources > 0 {
					events = append(events, igmpEvent{Group: group, Leave: false})
				} else {
					events = append(events, igmpEvent{Group: group, Leave: true})
				}
			case v3ChangeToIncludeMode:
				if numSources == 0 {
					events = append(events, igmpEvent{Group: group, Leave: true})
				} else {
					events = append(events, igmpEvent{Group: group, Leave: false})
				}
			case v3BlockOldSources:
				// Do not drop whole group on partial source block.
			}
		}
		return events
	default:
		return nil
	}
}

func isForwardableMulticast(ip [4]byte) bool {
	// Must be in 224.0.0.0/4
	if ip[0] < 224 || ip[0] > 239 {
		return false
	}
	// Never forward link-local 224.0.0.0/24 (all-hosts, routers, mDNS, IGMP, OSPF)
	if ip[0] == 224 && ip[1] == 0 && ip[2] == 0 {
		return false
	}
	// Never forward SSDP (239.255.255.250)
	if ip == [4]byte{239, 255, 255, 250} {
		return false
	}
	return true
}

func (p *Proxy) handleJoin(group [4]byte) {
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.running || p.joinFD < 0 {
		return
	}
	if existing, ok := p.groups[group]; ok {
		existing.lastReport = now
		existing.expiresAt = now.Add(p.cfg.GroupTimeout)
		return
	}

	if err := p.membershipOp(p.joinFD, syscall.IP_ADD_MEMBERSHIP, group, p.upstreamIdx); err != nil {
		if !errors.Is(err, syscall.EADDRINUSE) {
			p.lastError = fmt.Sprintf("upstream join %s: %v", ipv4String(group), err)
			log.Printf("igmpproxy: upstream join %s failed: %v", ipv4String(group), err)
			return
		}
	}
	p.groups[group] = &groupState{
		group:      group,
		joinedAt:   now,
		lastReport: now,
		expiresAt:  now.Add(p.cfg.GroupTimeout),
		sources:    make(map[[4]byte]time.Time),
	}
	log.Printf("igmpproxy: STB joined multicast group %s (upstream %s)", ipv4String(group), p.cfg.UpstreamInterface)
}

func (p *Proxy) handleLeave(group [4]byte) {
	p.mu.Lock()
	g, ok := p.groups[group]
	if !ok {
		p.mu.Unlock()
		return
	}
	if p.cfg.QuickLeave {
		p.removeGroupLocked(group, g)
		p.mu.Unlock()
		log.Printf("igmpproxy: STB quick-left multicast group %s", ipv4String(group))
		return
	}
	// Standard IGMPv2: send a group-specific query and shorten expiry to grace window.
	graceExpiry := time.Now().Add(defaultLeaveGrace)
	if g.expiresAt.After(graceExpiry) {
		g.expiresAt = graceExpiry
	}
	p.mu.Unlock()

	p.sendQuery(group, group, 20)
}

func (p *Proxy) expireGroups() {
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for group, g := range p.groups {
		if now.After(g.expiresAt) {
			p.removeGroupLocked(group, g)
			log.Printf("igmpproxy: expired multicast group %s", ipv4String(group))
		}
	}
}

func (p *Proxy) removeGroupLocked(group [4]byte, g *groupState) {
	for src := range g.sources {
		_ = p.delMFCLocked(src, group)
	}
	if p.joinFD >= 0 {
		_ = p.membershipOp(p.joinFD, syscall.IP_DROP_MEMBERSHIP, group, p.upstreamIdx)
	}
	delete(p.groups, group)
}

func (p *Proxy) sendQuery(dst [4]byte, group [4]byte, maxRespCode uint8) {
	p.mu.Lock()
	fd := p.queryFD
	srcIP := p.downIP
	p.mu.Unlock()
	if fd < 0 {
		return
	}
	pkt := buildIGMPv2QueryPacket(srcIP, dst, group, maxRespCode)
	sa := &syscall.SockaddrInet4{Addr: dst}
	if err := syscall.Sendto(fd, pkt, 0, sa); err != nil {
		p.setError(fmt.Errorf("send igmp query: %w", err))
		return
	}
	p.queriesSent.Add(1)
}

// buildIGMPv2QueryPacket constructs an IPv4 packet (with Router Alert option, TTL=1)
// carrying an RFC 2236 IGMPv2 Membership Query.
func buildIGMPv2QueryPacket(src, dst, group [4]byte, maxRespCode uint8) []byte {
	// 20 bytes base IPv4 header + 4 bytes Router Alert option = 24 bytes (IHL=6) + 8 bytes IGMP = 32 bytes.
	pkt := make([]byte, 32)
	pkt[0] = 0x46 // IPv4, IHL=6 (24 bytes)
	pkt[1] = 0xc0 // DSCP CS6
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
	pkt[8] = 1 // TTL=1
	pkt[9] = syscall.IPPROTO_IGMP
	copy(pkt[12:16], src[:])
	copy(pkt[16:20], dst[:])
	// IP Router Alert option (RFC 2113)
	pkt[20] = 0x94
	pkt[21] = 0x04
	pkt[22] = 0x00
	pkt[23] = 0x00
	binary.BigEndian.PutUint16(pkt[10:12], internetChecksum(pkt[:24]))

	// IGMPv2 Query payload
	igmp := pkt[24:32]
	igmp[0] = igmpTypeQuery
	igmp[1] = maxRespCode
	copy(igmp[4:8], group[:])
	binary.BigEndian.PutUint16(igmp[2:4], internetChecksum(igmp))
	return pkt
}

func internetChecksum(data []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func (p *Proxy) addVifLocked(vifi uint16, ifIndex int) error {
	vc := vifctl{
		Vifi:      vifi,
		Flags:     viffUseIndex,
		Threshold: 1,
		LclIdx:    int32(ifIndex),
	}
	return setsockoptBytes(p.mrtFD, syscall.IPPROTO_IP, mrtAddVif, unsafe.Pointer(&vc), unsafe.Sizeof(vc))
}

func (p *Proxy) delVifLocked(vifi uint16) error {
	vc := vifctl{Vifi: vifi}
	return setsockoptBytes(p.mrtFD, syscall.IPPROTO_IP, mrtDelVif, unsafe.Pointer(&vc), unsafe.Sizeof(vc))
}

func (p *Proxy) addMFCLocked(src, group [4]byte) error {
	mc := mfcctl{
		Origin:   src,
		McastGrp: group,
		Parent:   upstreamVif,
	}
	mc.TTLs[downstreamVif] = 1
	return setsockoptBytes(p.mrtFD, syscall.IPPROTO_IP, mrtAddMfc, unsafe.Pointer(&mc), unsafe.Sizeof(mc))
}

func (p *Proxy) delMFCLocked(src, group [4]byte) error {
	mc := mfcctl{
		Origin:   src,
		McastGrp: group,
		Parent:   upstreamVif,
	}
	return setsockoptBytes(p.mrtFD, syscall.IPPROTO_IP, mrtDelMfc, unsafe.Pointer(&mc), unsafe.Sizeof(mc))
}

func (p *Proxy) membershipOp(fd int, opt int, group [4]byte, ifIndex int) error {
	mreq := syscall.IPMreqn{
		Multiaddr: group,
		Ifindex:   int32(ifIndex),
	}
	return syscall.SetsockoptIPMreqn(fd, syscall.IPPROTO_IP, opt, &mreq)
}

func setsockoptBytes(fd, level, opt int, val unsafe.Pointer, size uintptr) error {
	_, _, errno := syscall.Syscall6(syscall.SYS_SETSOCKOPT, uintptr(fd), uintptr(level), uintptr(opt), uintptr(val), size, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func extractPktInfoIfIndex(oob []byte) int {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return 0
	}
	for _, msg := range msgs {
		if msg.Header.Level == syscall.IPPROTO_IP && msg.Header.Type == syscall.IP_PKTINFO && len(msg.Data) >= 4 {
			return int(binary.LittleEndian.Uint32(msg.Data[:4]))
		}
	}
	return 0
}

func interfaceIPv4(iface *net.Interface) ([4]byte, error) {
	addrs, err := iface.Addrs()
	if err != nil {
		return [4]byte{}, err
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		if ip4 := ipNet.IP.To4(); ip4 != nil {
			var out [4]byte
			copy(out[:], ip4)
			return out, nil
		}
	}
	return [4]byte{}, fmt.Errorf("no IPv4 address assigned")
}

func ipv4String(ip [4]byte) string {
	return net.IPv4(ip[0], ip[1], ip[2], ip[3]).String()
}

func (p *Proxy) setError(err error) {
	p.mu.Lock()
	p.lastError = err.Error()
	p.mu.Unlock()
}
