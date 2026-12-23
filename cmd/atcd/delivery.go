package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/delivery"
)

// newDelivery is the message delivery of `atcd run` (messaging.md, "Delivery by provider"): the routes into the
// sessions of this machine, over the real home directory, which holds the transcripts and rollouts that say a
// message was admitted, and the real tmux and Codex that atcd finds the way it finds the provider CLIs.
func newDelivery(logger *slog.Logger) (daemon.Delivery, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("message delivery needs the home directory: %w", err)
	}
	return delivery.New(delivery.Config{Home: home, Logger: logger}), nil
}
