package main

import (
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/gorilla/websocket"
)

func main() {
	conn, _, err := websocket.DefaultDialer.Dial("ws://localhost:8088/ws/udp/239.1.1.1:5000", nil)
	if err != nil {
		log.Fatal("dial:", err)
	}
	defer conn.Close()

	// Send hello
	hello := map[string]interface{}{
		"type":      "hello",
		"codecs":    []string{"avc1", "mp4a"},
		"userAgent": "GoTest/1.0",
	}
	data, _ := json.Marshal(hello)
	conn.WriteMessage(websocket.TextMessage, data)

	// Read welcome
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		log.Fatal("read welcome:", err)
	}
	fmt.Println("Welcome:", string(msg))

	var welcome struct {
		Type        string `json:"type"`
		Stream      string `json:"stream"`
		Codec       string `json:"codec"`
		MIMECodec   string `json:"mimeCodec"`
		InitSegment string `json:"initSegment"`
		UseHLS      bool   `json:"useHls"`
		Error       string `json:"error"`
	}
	json.Unmarshal(msg, &welcome)
	fmt.Printf("Type=%s Stream=%s Codec=%s UseHLS=%v\n", welcome.Type, welcome.Stream, welcome.MIMECodec, welcome.UseHLS)

	if welcome.UseHLS {
		fmt.Println("Server suggested HLS fallback")
		return
	}

	if welcome.InitSegment != "" {
		fmt.Printf("Init segment: %d base64 chars\n", len(welcome.InitSegment))
	}

	// Read binary fragments
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	fragCount := 0
	totalBytes := 0
	for fragCount < 5 {
		msgType, msg, err := conn.ReadMessage()
		if err != nil {
			log.Printf("read fragment %d: %v", fragCount, err)
			break
		}
		if msgType == websocket.BinaryMessage {
			fragCount++
			totalBytes += len(msg)
			fmt.Printf("Fragment #%d: %d bytes\n", fragCount, len(msg))
		} else {
			fmt.Printf("Text message: %s\n", string(msg[:min(len(msg), 100)]))
		}
	}

	fmt.Printf("\nReceived %d fragments, %d bytes total\n", fragCount, totalBytes)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
