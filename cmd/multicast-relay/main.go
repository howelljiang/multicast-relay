package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"multicast-relay/internal/config"
	"multicast-relay/internal/refresh"
	"multicast-relay/internal/server"
	"multicast-relay/internal/sniff"
	"multicast-relay/internal/stream"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "/etc/config/multicast-relay", "UCI config file path")
	flag.Parse()

	log.Printf("multicast-relay %s starting", version)

	// Load configuration
	cfg, err := config.LoadFromUCI(*configPath)
	if err != nil {
		log.Printf("WARNING: failed to load config from %s: %v (using defaults)", *configPath, err)
		cfg = config.DefaultConfig()
	}

	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid config: %v", err)
	}

	if !cfg.Enabled {
		log.Println("service disabled in config, exiting")
		return
	}

	rootCtx, stopRefresh := context.WithCancel(context.Background())
	defer stopRefresh()

	// Create stream manager
	manager := stream.NewManager(cfg)
	refresher := refresh.New(cfg)
	sniffer := sniff.NewManager(sniff.Config{
		Enabled:        cfg.SniffEnabled,
		Interface:      cfg.SniffInterface,
		OutputDir:      cfg.SniffOutputDir,
		SampleDir:      cfg.SniffSampleDir,
		MaxBodyBytes:   cfg.SniffMaxBodyBytes,
		RetentionHours: cfg.SniffRetentionHours,
	})
	if err := sniffer.Load(); err != nil {
		log.Printf("WARNING: failed to load sniff state: %v", err)
	}

	// Create HTTP server with all handlers (includes embedded web player)
	srv, err := server.New(cfg, manager, refresher, sniffer)
	if err != nil {
		log.Fatalf("create server: %v", err)
	}

	refresher.Start(rootCtx)
	if cfg.SniffEnabled {
		if err := sniffer.Start(rootCtx); err != nil {
			log.Printf("WARNING: failed to start sniffer: %v", err)
		}
	}

	// Start HTTP server
	go func() {
		if err := srv.ListenAndServe(); err != nil {
			log.Fatalf("server error: %v", err)
		}
	}()

	// Wait for shutdown signal
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	sig := <-sigCh

	log.Printf("received signal %v, shutting down...", sig)
	stopRefresh()
	sniffer.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv.Shutdown(ctx)
	manager.Shutdown()

	log.Println("shutdown complete")
}
