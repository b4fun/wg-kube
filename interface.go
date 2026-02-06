package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
)

const (
	// wgConfigDir is where wg-quick expects config files.
	wgConfigDir = "/etc/wireguard"
)

// configPath returns the wg-quick config file path for the given interface.
func configPath(ifName string) string {
	return filepath.Join(wgConfigDir, ifName+".conf")
}

// SetupInterface writes a wg-quick config file and brings the interface up
// using `wg-quick up <iface>`.
func SetupInterface(ifName, address string, listenPort int, privateKey string, peers []Peer) error {
	if err := os.MkdirAll(wgConfigDir, 0700); err != nil {
		return fmt.Errorf("failed to create config dir %s: %w", wgConfigDir, err)
	}

	config := GenerateFullConfig(privateKey, address, listenPort, ifName, peers)

	confPath := configPath(ifName)
	if err := os.WriteFile(confPath, []byte(config), 0600); err != nil {
		return fmt.Errorf("failed to write config file %s: %w", confPath, err)
	}

	if err := runCmd("wg-quick", "up", ifName); err != nil {
		return fmt.Errorf("wg-quick up %s failed: %w", ifName, err)
	}

	log.Printf("WireGuard interface %s up: address=%s listen-port=%d", ifName, address, listenPort)
	return nil
}

// TeardownInterface brings the WireGuard interface down using `wg-quick down <iface>`.
func TeardownInterface(ifName string) error {
	if err := runCmd("wg-quick", "down", ifName); err != nil {
		return fmt.Errorf("wg-quick down %s failed: %w", ifName, err)
	}

	os.Remove(configPath(ifName))

	log.Printf("WireGuard interface %s down", ifName)
	return nil
}

// ReconfigureInterface rewrites the wg-quick config and cycles the interface
// (wg-quick down + wg-quick up) to apply changes including routes.
//
// This causes a brief connectivity disruption (~100-500ms) for all existing
// peers on every peer change. We use wg-quick restart instead of `wg syncconf`
// because syncconf only updates the WireGuard cryptokey routing table — it does
// not add or remove kernel routes for peer AllowedIPs, leaving new peers
// unreachable.
//
// To eliminate the disruption, either:
//   - Use `wg syncconf` + manual `ip route add/del` per peer AllowedIPs change.
//   - Add a broad supernet route at startup (e.g. PostUp = ip route add
//     100.96.0.0/12 dev wg0) so all peer subnets are pre-routed, then use
//     `wg syncconf` for peer updates.
func ReconfigureInterface(ifName string, fullConfig string) error {
	confPath := configPath(ifName)
	if err := os.WriteFile(confPath, []byte(fullConfig), 0600); err != nil {
		return fmt.Errorf("failed to write config file %s: %w", confPath, err)
	}

	// Bring interface down (best-effort — may already be down)
	if err := runCmd("wg-quick", "down", ifName); err != nil {
		log.Printf("WARNING: wg-quick down %s failed (may not be up yet): %v", ifName, err)
	}

	if err := runCmd("wg-quick", "up", ifName); err != nil {
		return fmt.Errorf("wg-quick up %s failed: %w", ifName, err)
	}

	return nil
}

// runCmd executes a command and returns an error if it fails.
func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	log.Printf("exec: %s %v", name, args)
	return cmd.Run()
}
