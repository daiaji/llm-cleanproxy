package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"
)

// Run starts an HTTP server and shuts it down gracefully when ctx is canceled.
// closeFn (usually the proxy's Close) is always called before returning.
func Run(ctx context.Context, handler http.Handler, listenAddr string, shutdownGrace time.Duration, logger *log.Logger, closeFn func()) error {
	if logger == nil {
		logger = log.Default()
	}
	if shutdownGrace < 0 {
		shutdownGrace = 0
	}
	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Printf("server shutdown: %v", err)
		}
		err := <-errCh
		if closeFn != nil {
			closeFn()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case err := <-errCh:
		if closeFn != nil {
			closeFn()
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
