package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"multicast-relay/internal/codecscan"
	"multicast-relay/internal/config"
	"multicast-relay/internal/igmpproxy"
	"multicast-relay/internal/provider"
	"multicast-relay/internal/refresh"
	"multicast-relay/internal/server"
	"multicast-relay/internal/sniff"
	"multicast-relay/internal/stream"
	"multicast-relay/internal/transcode"
)

var version = "dev"

func main() {
	config.InitLocalTimezone()
	configPath := flag.String("config", "/etc/config/multicast-relay", "UCI config file path")
	flag.Parse()

	log.Printf("multicast-relay %s starting (tz=%s)", version, time.Local.String())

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

	rootCtx, stopAll := context.WithCancel(context.Background())
	defer stopAll()

	// Load provider scripts & models
	scripts, err := provider.LoadScripts(cfg.ProviderDir)
	if err != nil {
		log.Printf("WARNING: failed to load providers from %s: %v", cfg.ProviderDir, err)
	}
	providers := provider.NewScriptRuntime(scripts)

	// Create stream manager, codec scanner, native transcoder, refresher, IGMP proxy, and sniffer
	manager := stream.NewManager(cfg)
	codecScanner := codecscan.New(codecscan.Config{
		Interface:        cfg.MulticastInterface,
		SocketBufferSize: cfg.SocketBufferSize,
	})
	transcoder := transcode.NewManager(cfg)
	refresher := refresh.New(cfg, providers)

	igmpUpstream := cfg.IGMPUpstreamInterface
	if igmpUpstream == "" {
		igmpUpstream = cfg.MulticastInterface
	}
	igmpProxy := igmpproxy.New(igmpproxy.Config{
		Enabled:             cfg.IGMPProxyEnabled,
		UpstreamInterface:   igmpUpstream,
		DownstreamInterface: cfg.IGMPDownstreamInterface,
		QuickLeave:          cfg.IGMPQuickLeave,
	})

	sniffer := sniff.NewManager(sniff.Config{
		Enabled:          cfg.SniffEnabled,
		Interface:        cfg.SniffInterface,
		OutputDir:        cfg.SniffOutputDir,
		SampleDir:        cfg.SniffSampleDir,
		ProviderDir:      cfg.ProviderDir,
		ActiveProvider:   cfg.ActiveProvider,
		MaxBodyBytes:     cfg.SniffMaxBodyBytes,
		RetentionHours:   cfg.SniffRetentionHours,
		AutoExtractCreds: cfg.SniffAutoExtract,
		OnCredentialsUpdate: func(changes map[string]string) {
			if err := providers.Reload(cfg.ProviderDir); err != nil {
				log.Printf("WARNING: reload providers after credential update failed: %v", err)
			} else {
				log.Printf("providers reloaded automatically after STB credential update (%d fields)", len(changes))
			}
		},
	})
	if err := sniffer.Load(); err != nil {
		log.Printf("WARNING: failed to load sniff state: %v", err)
	}

	// Create HTTP server with all handlers (includes embedded web player)
	srv, err := server.New(cfg, manager, refresher, sniffer, codecScanner, providers, igmpProxy, transcoder)
	if err != nil {
		log.Fatalf("create server: %v", err)
	}

	refresher.Start(rootCtx)
	srv.StartCodecScan(rootCtx)
	if cfg.IGMPProxyEnabled {
		if err := igmpProxy.Start(rootCtx); err != nil {
			log.Printf("WARNING: failed to start IGMP proxy: %v", err)
		}
	}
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
	stopAll()
	sniffer.Stop()
	igmpProxy.Stop()
	transcoder.Shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv.Shutdown(ctx)
	manager.Shutdown()

	log.Println("shutdown complete")
}
