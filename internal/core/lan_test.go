package core

import (
	"net"
	"strings"
	"testing"
)

func TestValidateLANIPv4(t *testing.T) {
	valid := []string{"192.168.1.10", "10.0.0.5", "172.16.0.1", "172.31.255.254", "203.0.113.9"}
	for _, ip := range valid {
		got, err := ValidateLANIPv4(ip)
		if err != nil {
			t.Fatalf("ValidateLANIPv4(%q) error = %v, want nil", ip, err)
		}
		if got != ip {
			t.Fatalf("ValidateLANIPv4(%q) = %q, want %q", ip, got, ip)
		}
	}

	invalid := []string{
		"",
		"   ",
		"127.0.0.1",
		"127.10.20.30",
		"0.0.0.0",
		"0.1.2.3",
		"169.254.1.2",
		"224.0.0.1",
		"240.0.0.1",
		"255.255.255.255",
		"::1",
		"fe80::1",
		"::ffff:192.168.1.10",
		"192.168.01.10",
		"192.168.1.10 ",
		" 192.168.1.10",
		"192.168.1.10\n",
		"192.168.1.10\x00",
		"999.1.1.1",
		"not-an-ip",
	}
	for _, ip := range invalid {
		if got, err := ValidateLANIPv4(ip); err == nil {
			t.Fatalf("ValidateLANIPv4(%q) = %q, want error", ip, got)
		}
	}
}

func TestIsRFC1918IPv4(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"10.0.0.1", true},
		{"10.255.255.254", true},
		{"172.16.0.1", true},
		{"172.31.255.254", true},
		{"172.15.255.254", false},
		{"172.32.0.1", false},
		{"192.168.0.1", true},
		{"192.168.255.254", true},
		{"192.169.0.1", false},
		{"8.8.8.8", false},
		{"::1", false},
	}
	for _, tc := range cases {
		if got := IsRFC1918IPv4(net.ParseIP(tc.ip)); got != tc.want {
			t.Fatalf("IsRFC1918IPv4(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestRankLANIPv4CandidatesPrefersPhysicalRFC1918OverVirtualAndAPIPA(t *testing.T) {
	ifaces := []LANInterfaceSnapshot{
		{Name: "vEthernet (WSL)", Flags: net.FlagUp, IPs: []string{"172.24.160.1"}},
		{Name: "vEthernet (Default Switch)", Flags: net.FlagUp, IPs: []string{"172.28.128.1"}},
		{Name: "VMware Network Adapter VMnet8", Flags: net.FlagUp, IPs: []string{"192.168.220.1"}},
		{Name: "VirtualBox Host-Only Ethernet Adapter", Flags: net.FlagUp, IPs: []string{"192.168.56.1"}},
		{Name: "Loopback Pseudo-Interface 1", Flags: net.FlagUp | net.FlagLoopback, IPs: []string{"127.0.0.1"}},
		{Name: "Ethernet Down", Flags: 0, IPs: []string{"192.168.1.99"}},
		{Name: "Ethernet APIPA", Flags: net.FlagUp, IPs: []string{"169.254.12.34"}},
		{Name: "Tailscale", Flags: net.FlagUp, IPs: []string{"100.64.0.10"}},
		{Name: "OpenVPN TAP", Flags: net.FlagUp, IPs: []string{"10.8.0.2"}},
		{Name: "Wintun Tunnel", Flags: net.FlagUp, IPs: []string{"10.9.0.2"}},
		{Name: "ProtonVPN", Flags: net.FlagUp, IPs: []string{"10.10.0.2"}},
		{Name: "Mullvad VPN", Flags: net.FlagUp, IPs: []string{"10.11.0.2"}},
		{Name: "Cloudflare WARP", Flags: net.FlagUp, IPs: []string{"172.16.0.2"}},
		{Name: "Npcap Loopback", Flags: net.FlagUp, IPs: []string{"192.168.137.1"}},
		{Name: "Wi-Fi", Flags: net.FlagUp, IPs: []string{"fe80::1", "192.168.1.42"}},
		{Name: "Ethernet", Flags: net.FlagUp, IPs: []string{"10.0.0.15"}},
		{Name: "Wi-Fi Duplicate", Flags: net.FlagUp, IPs: []string{"192.168.1.42"}},
	}

	got := RankLANIPv4Candidates(ifaces)
	if len(got) != 2 {
		t.Fatalf("expected 2 non-virtual deduplicated candidates, got %d: %+v", len(got), got)
	}
	if got[0].IP != "192.168.1.42" || got[0].InterfaceName != "Wi-Fi" || !got[0].PrivateRFC1918 || got[0].Virtual {
		t.Fatalf("unexpected primary candidate: %+v", got[0])
	}
	if got[0].Score != 170 {
		t.Fatalf("expected Wi-Fi 192.168 score 170, got %d", got[0].Score)
	}
	if got[1].IP != "10.0.0.15" || got[1].Score != 160 {
		t.Fatalf("unexpected secondary candidate: %+v", got[1])
	}
}

func TestRankLANIPv4CandidatesFallbackAndDeterminism(t *testing.T) {
	onlyVirtual := []LANInterfaceSnapshot{
		{Name: "Hyper-V Virtual Switch", Flags: net.FlagUp, IPs: []string{"172.20.0.1"}},
		{Name: "VMnet1", Flags: net.FlagUp, IPs: []string{"192.168.100.1"}},
	}
	got := RankLANIPv4Candidates(onlyVirtual)
	if len(got) != 2 {
		t.Fatalf("expected virtual fallback candidates when no physical adapter exists, got %+v", got)
	}
	if got[0].IP != "192.168.100.1" || got[0].Score != -80 {
		t.Fatalf("unexpected top virtual fallback: %+v", got[0])
	}
	if got[1].IP != "172.20.0.1" || got[1].Score != -100 {
		t.Fatalf("unexpected second virtual fallback: %+v", got[1])
	}

	if empty := RankLANIPv4Candidates(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", empty)
	}
}

func TestRankLANIPv4CandidatesDemotesPointToPointVPN(t *testing.T) {
	ifaces := []LANInterfaceSnapshot{
		{
			Name:  "Corporate Tunnel",
			Flags: net.FlagUp | net.FlagPointToPoint,
			IPs:   []string{"10.8.0.2"},
		},
		{
			Name:  "Cisco AnyConnect Secure Mobility Client",
			Flags: net.FlagUp,
			IPs:   []string{"10.20.0.5"},
		},
		{
			Name:  "Fortinet SSL VPN Virtual Ethernet Adapter",
			Flags: net.FlagUp,
			IPs:   []string{"10.30.0.5"},
		},
		{
			Name:  "Palo Alto GlobalProtect",
			Flags: net.FlagUp,
			IPs:   []string{"10.40.0.5"},
		},
		{
			Name:  "Pulse Secure Juniper PPP",
			Flags: net.FlagUp,
			IPs:   []string{"10.50.0.5"},
		},
		{
			Name:  "Wi-Fi",
			Flags: net.FlagUp | net.FlagBroadcast,
			IPs:   []string{"172.16.0.5"},
		},
	}

	got := RankLANIPv4Candidates(ifaces)
	if len(got) != 1 {
		t.Fatalf("expected only physical Wi-Fi candidate when PointToPoint/VPN adapters exist, got %+v", got)
	}
	if got[0].IP != "172.16.0.5" || got[0].InterfaceName != "Wi-Fi" || got[0].Virtual {
		t.Fatalf("expected Wi-Fi 172.16.0.5 to win over PointToPoint 10.8.0.2, got %+v", got[0])
	}

	// Even when only PointToPoint VPN exists, it must be marked Virtual=true.
	onlyP2P := RankLANIPv4Candidates([]LANInterfaceSnapshot{
		{Name: "Unknown P2P", Flags: net.FlagUp | net.FlagPointToPoint, IPs: []string{"10.8.0.2"}},
	})
	if len(onlyP2P) != 1 || !onlyP2P[0].Virtual {
		t.Fatalf("expected PointToPoint adapter to be marked virtual=true, got %+v", onlyP2P)
	}
}

func TestBuildSSLIPDomain(t *testing.T) {
	cases := []struct {
		name   string
		slug   string
		ip     string
		want   string
		hasErr bool
	}{
		{name: "strips .test suffix", slug: "myapp.test", ip: "192.168.1.42", want: "myapp.192.168.1.42.sslip.io"},
		{name: "uppercase normalized", slug: "MyApp.TEST", ip: "10.0.0.8", want: "myapp.10.0.0.8.sslip.io"},
		{name: "multi-label preserved", slug: "api.shop.test", ip: "172.16.4.9", want: "api.shop.172.16.4.9.sslip.io"},
		{name: "bare slug", slug: "portal-v2", ip: "192.168.0.5", want: "portal-v2.192.168.0.5.sslip.io"},
		{name: "trims outer whitespace", slug: "  MyApp.test  ", ip: "192.168.1.42", want: "myapp.192.168.1.42.sslip.io"},
		{name: "empty slug", slug: "", ip: "192.168.1.1", hasErr: true},
		{name: "only .test", slug: ".test", ip: "192.168.1.1", hasErr: true},
		{name: "leading dash", slug: "-bad.test", ip: "192.168.1.1", hasErr: true},
		{name: "trailing dash", slug: "bad-.test", ip: "192.168.1.1", hasErr: true},
		{name: "double dot", slug: "a..b.test", ip: "192.168.1.1", hasErr: true},
		{name: "whitespace", slug: "bad app.test", ip: "192.168.1.1", hasErr: true},
		{name: "newline injection", slug: "app\nreturn 200;", ip: "192.168.1.1", hasErr: true},
		{name: "nginx semicolon", slug: "app;evil.test", ip: "192.168.1.1", hasErr: true},
		{name: "nginx braces", slug: "app{evil}.test", ip: "192.168.1.1", hasErr: true},
		{name: "quotes", slug: `app"evil.test`, ip: "192.168.1.1", hasErr: true},
		{name: "single quote", slug: "app'evil.test", ip: "192.168.1.1", hasErr: true},
		{name: "slash", slug: "app/evil.test", ip: "192.168.1.1", hasErr: true},
		{name: "backslash", slug: `app\evil.test`, ip: "192.168.1.1", hasErr: true},
		{name: "dollar", slug: "$host.test", ip: "192.168.1.1", hasErr: true},
		{name: "comment hash", slug: "app#evil.test", ip: "192.168.1.1", hasErr: true},
		{name: "invalid ip", slug: "app.test", ip: "127.0.0.1", hasErr: true},
		{name: "over 253 chars", slug: strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + "." + strings.Repeat("d", 60) + ".test", ip: "192.168.1.1", hasErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildSSLIPDomain(tc.slug, tc.ip)
			if tc.hasErr {
				if err == nil {
					t.Fatalf("BuildSSLIPDomain(%q, %q) = %q, want error", tc.slug, tc.ip, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("BuildSSLIPDomain(%q, %q) unexpected error: %v", tc.slug, tc.ip, err)
			}
			if got != tc.want {
				t.Fatalf("BuildSSLIPDomain(%q, %q) = %q, want %q", tc.slug, tc.ip, got, tc.want)
			}
		})
	}
}
