package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lgpay/sms-hub/server/internal/api"
	"github.com/lgpay/sms-hub/server/internal/config"
	"github.com/lgpay/sms-hub/server/internal/events"
	"github.com/lgpay/sms-hub/server/internal/ingest"
	"github.com/lgpay/sms-hub/server/internal/notifier"
	"github.com/lgpay/sms-hub/server/internal/store"
	"github.com/lgpay/sms-hub/server/internal/webui"
)

func main() {
	cfg := config.Load()

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open database failed (%s): %v", cfg.DBPath, err)
	}
	defer st.Close()

	ctx := context.Background()
	genPass, created, err := st.EnsureAdminUser(ctx, cfg.AdminUser, cfg.AdminPassword)
	if err != nil {
		log.Fatalf("init admin user failed: %v", err)
	}
	if created {
		if genPass != "" {
			log.Printf("initialized admin user %q with generated password: %s", cfg.AdminUser, genPass)
		} else {
			log.Printf("initialized admin user %q from ADMIN_PASSWORD", cfg.AdminUser)
		}
	}

	if pruned, err := st.EnforceMessageRetention(ctx); err == nil && pruned > 0 {
		log.Printf("pruned %d old messages per retention policy", pruned)
	}

	ev := events.NewBroker()
	disp := notifier.NewDispatcher(st, ev)
	ingester := ingest.New(st, disp, ev)
	webFS, err := webui.DistFS()
	if err != nil {
		log.Fatalf("load embedded web assets failed: %v", err)
	}

	srv := api.NewServer(cfg, st, ingester, ev, disp, webFS)
	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("sms-hub listening on :%s (db=%s)", cfg.Port, cfg.DBPath)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ev.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown error: %v", err)
	}
	disp.Wait()
}
