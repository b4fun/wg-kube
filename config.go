package main

import (
	"fmt"
	"io"
	"strings"
)

// Peer represents a WireGuard peer configuration.
type Peer struct {
	PublicKey           string
	Endpoint            string   // "IP:port", empty if hub waits for peer to initiate
	AllowedIPs          []string // CIDRs this peer can route
	PersistentKeepalive int      // seconds, 0 to disable
}

// GenerateFullConfig generates a complete wg-quick compatible config file.
// This includes Address, PostUp/PostDown for IP forwarding and iptables rules,
// and is used for `wg-quick up`.
func GenerateFullConfig(privateKey string, address string, listenPort int, ifName string, peers []Peer) string {
	var sb strings.Builder

	fmt.Fprintf(&sb, "[Interface]\n")
	fmt.Fprintf(&sb, "Address = %s\n", address)
	fmt.Fprintf(&sb, "ListenPort = %d\n", listenPort)
	fmt.Fprintf(&sb, "PrivateKey = %s\n", privateKey)

	// Enable IP forwarding and set up iptables FORWARD rules via PostUp/PostDown
	fmt.Fprintf(&sb, "PostUp = sysctl -w net.ipv4.ip_forward=1\n")
	fmt.Fprintf(&sb, "PostUp = iptables -A FORWARD -i %s -j ACCEPT\n", ifName)
	fmt.Fprintf(&sb, "PostUp = iptables -A FORWARD -o %s -j ACCEPT\n", ifName)
	fmt.Fprintf(&sb, "PostDown = iptables -D FORWARD -i %s -j ACCEPT\n", ifName)
	fmt.Fprintf(&sb, "PostDown = iptables -D FORWARD -o %s -j ACCEPT\n", ifName)

	for _, peer := range peers {
		writePeerSection(&sb, peer)
	}

	return sb.String()
}

// writePeerSection writes a [Peer] block to the writer.
func writePeerSection(w io.Writer, peer Peer) {
	fmt.Fprintf(w, "\n[Peer]\n")
	fmt.Fprintf(w, "PublicKey = %s\n", peer.PublicKey)
	if peer.Endpoint != "" {
		fmt.Fprintf(w, "Endpoint = %s\n", peer.Endpoint)
	}
	if len(peer.AllowedIPs) > 0 {
		fmt.Fprintf(w, "AllowedIPs = %s\n", strings.Join(peer.AllowedIPs, ", "))
	}
	if peer.PersistentKeepalive > 0 {
		fmt.Fprintf(w, "PersistentKeepalive = %d\n", peer.PersistentKeepalive)
	}
}

// splitAllowedIPs splits a comma-separated list of CIDRs into a string slice,
// trimming whitespace from each entry.
func splitAllowedIPs(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			result = append(result, p)
		}
	}
	return result
}
