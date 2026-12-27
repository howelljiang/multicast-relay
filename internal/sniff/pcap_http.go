package sniff

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	dltEthernet = 1
	dltRaw      = 101
	dltRawOpen  = 12
	dltLinuxSLL = 113
	dltLinuxSL2 = 276

	maxStreamBufferBytes = 4 * 1024 * 1024
	streamIdleTimeout    = 30 * time.Second
)

// CapturedExchange is a reassembled, unredacted HTTP request/response pair.
type CapturedExchange struct {
	Timestamp time.Time
	SrcIP     string
	DstIP     string
	DstPort   uint16
	Request   HTTPMessage
	Response  HTTPResponse
}

type flowKey struct {
	srcIP   [4]byte
	srcPort uint16
	dstIP   [4]byte
	dstPort uint16
}

func (k flowKey) reverse() flowKey {
	return flowKey{
		srcIP:   k.dstIP,
		srcPort: k.dstPort,
		dstIP:   k.srcIP,
		dstPort: k.srcPort,
	}
}

type tcpSegment struct {
	seq  uint32
	data []byte
}

type tcpHalf struct {
	initialized bool
	nextSeq     uint32
	pending     []tcpSegment
	buf         bytes.Buffer
	lastSeen    time.Time
}

func (h *tcpHalf) push(seq uint32, payload []byte, now time.Time) {
	h.lastSeen = now
	if len(payload) == 0 {
		return
	}
	if h.buf.Len() > maxStreamBufferBytes {
		return
	}
	cp := make([]byte, len(payload))
	copy(cp, payload)

	if !h.initialized {
		h.initialized = true
		h.nextSeq = seq + uint32(len(cp))
		h.buf.Write(cp)
		return
	}

	diff := int32(seq - h.nextSeq)
	if diff == 0 {
		h.buf.Write(cp)
		h.nextSeq += uint32(len(cp))
		h.drainPending()
		return
	}
	if diff < 0 {
		// Retransmission or partial overlap.
		overlap := int(-diff)
		if overlap >= len(cp) {
			return
		}
		tail := cp[overlap:]
		h.buf.Write(tail)
		h.nextSeq += uint32(len(tail))
		h.drainPending()
		return
	}
	// Out-of-order future segment.
	if len(h.pending) < 64 {
		h.pending = append(h.pending, tcpSegment{seq: seq, data: cp})
	}
}

func (h *tcpHalf) drainPending() {
	if len(h.pending) == 0 {
		return
	}
	sort.Slice(h.pending, func(i, j int) bool {
		return int32(h.pending[i].seq-h.pending[j].seq) < 0
	})
	kept := h.pending[:0]
	for _, seg := range h.pending {
		diff := int32(seg.seq - h.nextSeq)
		if diff == 0 {
			h.buf.Write(seg.data)
			h.nextSeq += uint32(len(seg.data))
		} else if diff < 0 {
			overlap := int(-diff)
			if overlap < len(seg.data) {
				tail := seg.data[overlap:]
				h.buf.Write(tail)
				h.nextSeq += uint32(len(tail))
			}
		} else {
			kept = append(kept, seg)
		}
	}
	h.pending = kept
}

type tcpConversation struct {
	key        flowKey
	reqStream  tcpHalf
	respStream tcpHalf
	pendingReq []HTTPMessage
	lastSeen   time.Time
}

// StreamAssembler parses PCAP/PCAPNG packets and emits reassembled HTTP exchanges.
type StreamAssembler struct {
	maxBodyBytes int
	convs        map[flowKey]*tcpConversation
	onExchange   func(CapturedExchange)
	lastSweep    time.Time
}

func NewStreamAssembler(maxBodyBytes int, onExchange func(CapturedExchange)) *StreamAssembler {
	if maxBodyBytes <= 0 {
		maxBodyBytes = 1024 * 1024
	}
	return &StreamAssembler{
		maxBodyBytes: maxBodyBytes,
		convs:        make(map[flowKey]*tcpConversation),
		onExchange:   onExchange,
		lastSweep:    time.Now(),
	}
}

// ParseCaptureStream reads a PCAP or PCAPNG byte stream until EOF.
func (a *StreamAssembler) ParseCaptureStream(r io.Reader) error {
	br := bufio.NewReaderSize(r, 64*1024)
	magic, err := br.Peek(4)
	if err != nil {
		if err == io.EOF {
			return nil
		}
		return err
	}
	m := binary.LittleEndian.Uint32(magic)
	switch m {
	case 0x0a0d0d0a:
		return a.parsePCAPNG(br)
	case 0xa1b2c3d4, 0xa1b23c4d:
		return a.parsePCAP(br, binary.LittleEndian, m == 0xa1b23c4d)
	case 0xd4c3b2a1, 0x4d3cb2a1:
		return a.parsePCAP(br, binary.BigEndian, m == 0x4d3cb2a1)
	default:
		return fmt.Errorf("unsupported capture magic: %x", magic)
	}
}

func (a *StreamAssembler) parsePCAP(r io.Reader, bo binary.ByteOrder, nano bool) error {
	var hdr [24]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	linkType := bo.Uint32(hdr[20:24])
	var pktHdr [16]byte
	for {
		if _, err := io.ReadFull(r, pktHdr[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				a.FlushAll()
				return nil
			}
			return err
		}
		tsSec := int64(bo.Uint32(pktHdr[0:4]))
		tsSub := int64(bo.Uint32(pktHdr[4:8]))
		inclLen := bo.Uint32(pktHdr[8:12])
		if inclLen > 16*1024*1024 {
			return fmt.Errorf("invalid pcap packet length %d", inclLen)
		}
		pkt := make([]byte, inclLen)
		if _, err := io.ReadFull(r, pkt); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				a.FlushAll()
				return nil
			}
			return err
		}
		ts := time.Unix(tsSec, tsSub*1000)
		if nano {
			ts = time.Unix(tsSec, tsSub)
		}
		a.FeedPacket(linkType, pkt, ts)
	}
}

func (a *StreamAssembler) parsePCAPNG(r io.Reader) error {
	var bo binary.ByteOrder = binary.LittleEndian
	linkTypes := []uint32{}
	var blockHdr [8]byte
	for {
		if _, err := io.ReadFull(r, blockHdr[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				a.FlushAll()
				return nil
			}
			return err
		}
		blockType := bo.Uint32(blockHdr[0:4])
		blockLen := bo.Uint32(blockHdr[4:8])
		if blockType == 0x0a0d0d0a {
			// Section Header Block: determine endianness from Byte-Order Magic at offset 8.
			var shbPrefix [4]byte
			if _, err := io.ReadFull(r, shbPrefix[:]); err != nil {
				return err
			}
			if binary.LittleEndian.Uint32(shbPrefix[:]) == 0x1a2b3c4d {
				bo = binary.LittleEndian
			} else {
				bo = binary.BigEndian
			}
			blockLen = bo.Uint32(blockHdr[4:8])
			if blockLen < 16 {
				return fmt.Errorf("invalid pcapng shb length %d", blockLen)
			}
			if _, err := io.CopyN(io.Discard, r, int64(blockLen-12)); err != nil {
				return err
			}
			linkTypes = linkTypes[:0]
			continue
		}
		if blockLen < 12 || blockLen > 32*1024*1024 {
			return fmt.Errorf("invalid pcapng block length %d (type=0x%x)", blockLen, blockType)
		}
		bodyLen := int(blockLen) - 12
		body := make([]byte, bodyLen)
		if _, err := io.ReadFull(r, body); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				a.FlushAll()
				return nil
			}
			return err
		}
		var trailer [4]byte
		if _, err := io.ReadFull(r, trailer[:]); err != nil {
			a.FlushAll()
			return nil
		}

		switch blockType {
		case 0x00000001: // Interface Description Block
			if len(body) >= 4 {
				linkTypes = append(linkTypes, uint32(bo.Uint16(body[0:2])))
			}
		case 0x00000006: // Enhanced Packet Block
			if len(body) < 20 {
				continue
			}
			ifaceID := int(bo.Uint32(body[0:4]))
			tsHigh := uint64(bo.Uint32(body[4:8]))
			tsLow := uint64(bo.Uint32(body[8:12]))
			capLen := int(bo.Uint32(body[12:16]))
			if 20+capLen > len(body) {
				continue
			}
			linkType := uint32(dltEthernet)
			if ifaceID >= 0 && ifaceID < len(linkTypes) {
				linkType = linkTypes[ifaceID]
			}
			tsMicros := (tsHigh << 32) | tsLow
			ts := time.Unix(int64(tsMicros/1000000), int64((tsMicros%1000000)*1000))
			a.FeedPacket(linkType, body[20:20+capLen], ts)
		case 0x00000003: // Simple Packet Block
			if len(body) < 4 {
				continue
			}
			linkType := uint32(dltEthernet)
			if len(linkTypes) > 0 {
				linkType = linkTypes[0]
			}
			a.FeedPacket(linkType, body[4:], time.Now())
		}
	}
}

func (a *StreamAssembler) FeedPacket(linkType uint32, pkt []byte, ts time.Time) {
	ipPkt := stripLinkHeader(linkType, pkt)
	if len(ipPkt) < 20 {
		return
	}
	if ipPkt[0]>>4 != 4 {
		return
	}
	ihl := int(ipPkt[0]&0x0f) * 4
	if ihl < 20 || len(ipPkt) < ihl+20 {
		return
	}
	if ipPkt[9] != 6 { // TCP only
		return
	}
	totalLen := int(binary.BigEndian.Uint16(ipPkt[2:4]))
	if totalLen > len(ipPkt) {
		totalLen = len(ipPkt)
	}
	if totalLen < ihl+20 {
		return
	}

	var srcIP, dstIP [4]byte
	copy(srcIP[:], ipPkt[12:16])
	copy(dstIP[:], ipPkt[16:20])

	tcp := ipPkt[ihl:totalLen]
	srcPort := binary.BigEndian.Uint16(tcp[0:2])
	dstPort := binary.BigEndian.Uint16(tcp[2:4])
	seq := binary.BigEndian.Uint32(tcp[4:8])
	dataOffset := int(tcp[12]>>4) * 4
	flags := tcp[13]
	if dataOffset < 20 || dataOffset > len(tcp) {
		return
	}
	payload := tcp[dataOffset:]
	isFINOrRST := (flags&0x01) != 0 || (flags&0x04) != 0
	isSYN := (flags&0x02) != 0 && (flags&0x10) == 0

	fwd := flowKey{srcIP: srcIP, srcPort: srcPort, dstIP: dstIP, dstPort: dstPort}
	rev := fwd.reverse()

	if conv, ok := a.convs[fwd]; ok {
		if isSYN {
			a.flushConversation(conv)
			delete(a.convs, fwd)
		} else {
			conv.lastSeen = ts
			conv.reqStream.push(seq, payload, ts)
			a.tryParseConversation(conv, ts, isFINOrRST)
			if isFINOrRST {
				a.flushConversation(conv)
				delete(a.convs, fwd)
			}
			a.maybeSweep(ts)
			return
		}
	}

	if conv, ok := a.convs[rev]; ok {
		conv.lastSeen = ts
		conv.respStream.push(seq, payload, ts)
		a.tryParseConversation(conv, ts, isFINOrRST)
		if isFINOrRST {
			a.flushConversation(conv)
			delete(a.convs, rev)
		}
		a.maybeSweep(ts)
		return
	}

	// Create a new conversation on client SYN or when we see an HTTP request line.
	if isSYN {
		conv := &tcpConversation{key: fwd, lastSeen: ts}
		conv.reqStream.initialized = true
		conv.reqStream.nextSeq = seq + 1
		conv.reqStream.lastSeen = ts
		a.convs[fwd] = conv
	} else if len(payload) > 0 && startsWithHTTPMethod(payload) {
		conv := &tcpConversation{key: fwd, lastSeen: ts}
		conv.reqStream.push(seq, payload, ts)
		a.convs[fwd] = conv
		a.tryParseConversation(conv, ts, isFINOrRST)
	}
	a.maybeSweep(ts)
}

func (a *StreamAssembler) FlushAll() {
	for key, conv := range a.convs {
		a.flushConversation(conv)
		delete(a.convs, key)
	}
}

func (a *StreamAssembler) maybeSweep(now time.Time) {
	if now.Sub(a.lastSweep) < 10*time.Second {
		return
	}
	a.lastSweep = now
	for key, conv := range a.convs {
		if now.Sub(conv.lastSeen) > streamIdleTimeout {
			a.flushConversation(conv)
			delete(a.convs, key)
		}
	}
}

func (a *StreamAssembler) tryParseConversation(conv *tcpConversation, ts time.Time, eof bool) {
	// Parse any complete requests.
	for conv.reqStream.buf.Len() > 0 {
		msg, consumed, ok := parseHTTPRequestBytes(conv.reqStream.buf.Bytes(), a.maxBodyBytes, eof)
		if !ok {
			break
		}
		conv.reqStream.buf.Next(consumed)
		conv.pendingReq = append(conv.pendingReq, msg)
	}

	// Parse any complete responses and pair with pending requests.
	for conv.respStream.buf.Len() > 0 && len(conv.pendingReq) > 0 {
		resp, consumed, ok := parseHTTPResponseBytes(conv.respStream.buf.Bytes(), a.maxBodyBytes, eof)
		if !ok {
			break
		}
		conv.respStream.buf.Next(consumed)
		req := conv.pendingReq[0]
		conv.pendingReq = conv.pendingReq[1:]
		a.emitExchange(conv.key, req, resp, ts)
	}
}

func (a *StreamAssembler) flushConversation(conv *tcpConversation) {
	a.tryParseConversation(conv, conv.lastSeen, true)
	for _, req := range conv.pendingReq {
		a.emitExchange(conv.key, req, HTTPResponse{}, conv.lastSeen)
	}
	conv.pendingReq = nil
}

func (a *StreamAssembler) emitExchange(key flowKey, req HTTPMessage, resp HTTPResponse, ts time.Time) {
	if a.onExchange == nil {
		return
	}
	if req.Host == "" {
		if key.dstPort == 80 {
			req.Host = net.IPv4(key.dstIP[0], key.dstIP[1], key.dstIP[2], key.dstIP[3]).String()
		} else {
			req.Host = fmt.Sprintf("%s:%d", net.IPv4(key.dstIP[0], key.dstIP[1], key.dstIP[2], key.dstIP[3]).String(), key.dstPort)
		}
		if strings.HasPrefix(req.Path, "/") {
			req.URL = "http://" + req.Host + req.Path
		}
	}
	a.onExchange(CapturedExchange{
		Timestamp: ts,
		SrcIP:     net.IPv4(key.srcIP[0], key.srcIP[1], key.srcIP[2], key.srcIP[3]).String(),
		DstIP:     net.IPv4(key.dstIP[0], key.dstIP[1], key.dstIP[2], key.dstIP[3]).String(),
		DstPort:   key.dstPort,
		Request:   req,
		Response:  resp,
	})
}

func stripLinkHeader(linkType uint32, pkt []byte) []byte {
	switch linkType {
	case dltEthernet:
		if len(pkt) < 14 {
			return nil
		}
		etherType := binary.BigEndian.Uint16(pkt[12:14])
		offset := 14
		// Unwrap 802.1Q / QinQ VLAN tags.
		for etherType == 0x8100 || etherType == 0x88a8 {
			if len(pkt) < offset+4 {
				return nil
			}
			etherType = binary.BigEndian.Uint16(pkt[offset+2 : offset+4])
			offset += 4
		}
		if etherType != 0x0800 {
			return nil
		}
		return pkt[offset:]
	case dltLinuxSLL:
		if len(pkt) < 16 {
			return nil
		}
		if binary.BigEndian.Uint16(pkt[14:16]) != 0x0800 {
			return nil
		}
		return pkt[16:]
	case dltLinuxSL2:
		if len(pkt) < 20 {
			return nil
		}
		if binary.BigEndian.Uint16(pkt[0:2]) != 0x0800 {
			return nil
		}
		return pkt[20:]
	case dltRaw, dltRawOpen:
		return pkt
	default:
		return nil
	}
}

func startsWithHTTPMethod(b []byte) bool {
	for _, prefix := range []string{"GET ", "POST ", "PUT ", "DELETE ", "PATCH ", "HEAD "} {
		if bytes.HasPrefix(b, []byte(prefix)) {
			return true
		}
	}
	return false
}

func parseHTTPRequestBytes(data []byte, maxBody int, eof bool) (HTTPMessage, int, bool) {
	hdrEnd := bytes.Index(data, []byte("\r\n\r\n"))
	sepLen := 4
	if hdrEnd < 0 {
		hdrEnd = bytes.Index(data, []byte("\n\n"))
		sepLen = 2
	}
	if hdrEnd < 0 {
		return HTTPMessage{}, 0, false
	}
	bodyStart := hdrEnd + sepLen

	req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(data[:bodyStart])))
	if err != nil {
		return HTTPMessage{}, 0, false
	}

	contentLen := req.ContentLength
	isChunked := hasChunkedEncoding(req.TransferEncoding, req.Header.Get("Transfer-Encoding"))
	var rawBody []byte
	consumed := bodyStart

	if isChunked {
		decoded, chunkConsumed, ok := decodeChunkedBody(data[bodyStart:])
		if !ok {
			if !eof {
				return HTTPMessage{}, 0, false
			}
			rawBody = data[bodyStart:]
			consumed = len(data)
		} else {
			rawBody = decoded
			consumed = bodyStart + chunkConsumed
		}
	} else if contentLen > 0 {
		if int64(len(data)-bodyStart) < contentLen {
			if !eof {
				return HTTPMessage{}, 0, false
			}
			rawBody = data[bodyStart:]
			consumed = len(data)
		} else {
			rawBody = data[bodyStart : bodyStart+int(contentLen)]
			consumed = bodyStart + int(contentLen)
		}
	}

	headers := map[string]string{}
	for k, vals := range req.Header {
		headers[k] = strings.Join(vals, ", ")
	}
	host := req.Host
	if host != "" {
		headers["Host"] = host
	}
	rawPath := req.RequestURI
	fullURL := rawPath
	if host != "" && strings.HasPrefix(rawPath, "/") {
		fullURL = "http://" + host + rawPath
	}
	query := ""
	if idx := strings.Index(rawPath, "?"); idx >= 0 {
		query = rawPath[idx+1:]
	}
	bodyBytes := maybeGunzip(rawBody, req.Header.Get("Content-Encoding"))
	bodyStr := limitString(string(bodyBytes), maxBody)

	return HTTPMessage{
		Method:     req.Method,
		URL:        fullURL,
		Host:       host,
		Path:       rawPath,
		Query:      query,
		Headers:    headers,
		BodySample: bodyStr,
		BodyHash:   HashBody(bodyBytes),
		BodyBytes:  len(bodyBytes),
	}, consumed, true
}

func parseHTTPResponseBytes(data []byte, maxBody int, eof bool) (HTTPResponse, int, bool) {
	idx := bytes.Index(data, []byte("HTTP/1."))
	if idx < 0 {
		return HTTPResponse{}, 0, false
	}
	if idx > 0 {
		data = data[idx:]
	}
	hdrEnd := bytes.Index(data, []byte("\r\n\r\n"))
	sepLen := 4
	if hdrEnd < 0 {
		hdrEnd = bytes.Index(data, []byte("\n\n"))
		sepLen = 2
	}
	if hdrEnd < 0 {
		return HTTPResponse{}, 0, false
	}
	bodyStart := hdrEnd + sepLen

	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(data[:bodyStart])), nil)
	if err != nil {
		return HTTPResponse{}, 0, false
	}
	defer resp.Body.Close()

	contentLen := resp.ContentLength
	isChunked := hasChunkedEncoding(resp.TransferEncoding, resp.Header.Get("Transfer-Encoding"))
	var rawBody []byte
	consumed := idx + bodyStart

	if isChunked {
		decoded, chunkConsumed, ok := decodeChunkedBody(data[bodyStart:])
		if !ok {
			if !eof {
				return HTTPResponse{}, 0, false
			}
			rawBody = data[bodyStart:]
			consumed = idx + len(data)
		} else {
			rawBody = decoded
			consumed = idx + bodyStart + chunkConsumed
		}
	} else if contentLen >= 0 {
		if int64(len(data)-bodyStart) < contentLen {
			if !eof {
				return HTTPResponse{}, 0, false
			}
			rawBody = data[bodyStart:]
			consumed = idx + len(data)
		} else {
			rawBody = data[bodyStart : bodyStart+int(contentLen)]
			consumed = idx + bodyStart + int(contentLen)
		}
	} else {
		// Unknown length (Connection: close): wait for EOF unless next HTTP response starts.
		if !eof {
			nextResp := bytes.Index(data[bodyStart:], []byte("HTTP/1."))
			if nextResp < 0 {
				return HTTPResponse{}, 0, false
			}
			rawBody = data[bodyStart : bodyStart+nextResp]
			consumed = idx + bodyStart + nextResp
		} else {
			rawBody = data[bodyStart:]
			consumed = idx + len(data)
		}
	}

	headers := map[string]string{}
	for k, vals := range resp.Header {
		headers[k] = strings.Join(vals, ", ")
	}
	bodyBytes := maybeGunzip(rawBody, resp.Header.Get("Content-Encoding"))
	bodyStr := limitString(string(bodyBytes), maxBody)

	return HTTPResponse{
		Status:      resp.StatusCode,
		Headers:     headers,
		ContentType: headers["Content-Type"],
		BodySample:  bodyStr,
		BodyHash:    HashBody(bodyBytes),
		BodyBytes:   len(bodyBytes),
	}, consumed, true
}

func hasChunkedEncoding(te []string, headerVal string) bool {
	for _, v := range te {
		if strings.EqualFold(strings.TrimSpace(v), "chunked") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(headerVal), "chunked")
}

func decodeChunkedBody(data []byte) ([]byte, int, bool) {
	var out bytes.Buffer
	pos := 0
	for {
		lineEnd := bytes.Index(data[pos:], []byte("\r\n"))
		if lineEnd < 0 {
			return nil, 0, false
		}
		sizeLine := strings.TrimSpace(string(data[pos : pos+lineEnd]))
		if semi := strings.IndexByte(sizeLine, ';'); semi >= 0 {
			sizeLine = strings.TrimSpace(sizeLine[:semi])
		}
		var chunkSize int
		if _, err := fmt.Sscanf(sizeLine, "%x", &chunkSize); err != nil {
			return nil, 0, false
		}
		pos += lineEnd + 2
		if chunkSize == 0 {
			// Skip trailing CRLF (and optional trailers).
			if bytes.HasPrefix(data[pos:], []byte("\r\n")) {
				pos += 2
			} else if end := bytes.Index(data[pos:], []byte("\r\n\r\n")); end >= 0 {
				pos += end + 4
			}
			return out.Bytes(), pos, true
		}
		if pos+chunkSize+2 > len(data) {
			return nil, 0, false
		}
		out.Write(data[pos : pos+chunkSize])
		pos += chunkSize + 2
	}
}

func maybeGunzip(raw []byte, contentEncoding string) []byte {
	if len(raw) < 2 {
		return raw
	}
	isGzip := strings.Contains(strings.ToLower(contentEncoding), "gzip") || (raw[0] == 0x1f && raw[1] == 0x8b)
	if !isGzip {
		return raw
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return raw
	}
	defer zr.Close()
	decoded, err := io.ReadAll(io.LimitReader(zr, 8*1024*1024))
	if err != nil || len(decoded) == 0 {
		return raw
	}
	return decoded
}
