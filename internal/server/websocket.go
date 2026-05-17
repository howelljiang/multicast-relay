package server

import (
	"encoding/base64"
	"log"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"multicast-relay/internal/codec"
	"multicast-relay/internal/config"
	"multicast-relay/internal/stream"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 65536,
	CheckOrigin: func(r *http.Request) bool {
		return true // Allow all origins for LAN service
	},
}

func handleWS(w http.ResponseWriter, r *http.Request, manager *stream.Manager, cfg *config.Config, proto, host string, port int) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("ws upgrade error: %v", err)
		return
	}
	defer conn.Close()

	// Set read deadline for hello message
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))

	// Read hello message for codec negotiation
	_, msg, err := conn.ReadMessage()
	if err != nil {
		log.Printf("ws read hello: %v", err)
		return
	}

	hello, err := codec.ParseHello(msg)
	if err != nil {
		log.Printf("ws parse hello: %v", err)
		// Use defaults if hello parse fails
		hello = &codec.HelloMessage{
			Type:      "hello",
			Codecs:    []string{"avc1", "mp4a"},
			UserAgent: r.UserAgent(),
		}
	}

	// Clear read deadline for streaming
	conn.SetReadDeadline(time.Time{})

	// Subscribe to stream
	clientID := generateClientID()
	sub, st, err := manager.Subscribe(proto, host, port, cfg.MulticastInterface, clientID)
	if err != nil {
		log.Printf("subscribe error: %v", err)
		return
	}
	defer func() {
		manager.Unsubscribe(proto, host, port, clientID)
	}()

	// Codec negotiation
	caps := codec.ParseCapabilities(hello)

	// Wait for PMT info to determine stream codec
	pmt := st.PMTInfo()
	videoCodec := "unknown"
	if pmt != nil {
		videoCodec = pmt.VideoCodec
	}

	select {
	case <-st.FMP4Muxer().InitReady():
	case <-time.After(15 * time.Second):
		welcome := codec.Negotiate(caps, videoCodec)
		welcome.Stream = st.Key
		welcome.UseHLS = true
		welcomeJSON, _ := codec.BuildWelcomeJSON(welcome)
		conn.WriteMessage(websocket.TextMessage, welcomeJSON)
		return
	}

	initSeg := st.FMP4Muxer().InitSegment()
	welcome := codec.NegotiateWithInitSegment(caps, videoCodec, initSeg)

	if welcome.UseHLS {
		// Tell client to use HLS instead
		welcome.Stream = st.Key
		welcomeJSON, _ := codec.BuildWelcomeJSON(welcome)
		conn.WriteMessage(websocket.TextMessage, welcomeJSON)
		return
	}

	// Send welcome with init segment.
	welcome.Stream = st.Key
	if initSeg != nil {
		welcome.InitSegment = base64.StdEncoding.EncodeToString(initSeg)
	}

	welcomeJSON, err := codec.BuildWelcomeJSON(welcome)
	if err != nil {
		log.Printf("build welcome: %v", err)
		return
	}

	if err := conn.WriteMessage(websocket.TextMessage, welcomeJSON); err != nil {
		log.Printf("send welcome: %v", err)
		return
	}

	// Start ping/pong keepalive
	go pingLoop(conn, sub)

	// Push loop: read fragments from subscriber, write to WebSocket
	for {
		select {
		case fragment, ok := <-sub.Ch():
			if !ok {
				return // subscriber closed
			}
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.BinaryMessage, fragment); err != nil {
				return // client disconnected
			}
		case <-sub.Done():
			return
		}
	}
}

func pingLoop(conn *websocket.Conn, sub *stream.Subscriber) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-sub.Done():
			return
		}
	}
}

var clientCounter uint64

func generateClientID() string {
	clientCounter++
	return time.Now().Format("20060102-150405") + "-" + randomString(6)
}

func randomString(n int) string {
	const letters = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = letters[clientCounter%uint64(len(letters))]
		clientCounter++
	}
	return string(b)
}
