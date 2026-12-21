package core

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

const (
	maxSSLIPDomainLength = 253
	sslipSuffix          = ".sslip.io"
)

// ErrNoLANIPv4 menandakan tidak ada alamat IPv4 LAN non-loopback yang aktif.
var ErrNoLANIPv4 = errors.New("tidak ada alamat IPv4 LAN aktif yang terdeteksi")

var (
	sslipLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

	virtualAdapterKeywords = []string{
		"vethernet",
		"wsl",
		"virtualbox",
		"vbox",
		"vmware",
		"vmnet",
		"hyper-v",
		"loopback",
		"docker",
		"tailscale",
		"zerotier",
		"wireguard",
		"nordlynx",
		"hamachi",
		"radmin",
		"tap-windows",
		"openvpn",
		"wintun",
		"proton",
		"mullvad",
		"anyconnect",
		"cisco",
		"fortinet",
		"fortissl",
		"globalprotect",
		"palo alto",
		"pulse",
		"juniper",
		"ppp",
		"cloudflare",
		"warp",
		"npcap",
		"bluetooth",
		"teredo",
		"isatap",
	}

	preferredPhysicalAdapterKeywords = []string{
		"wi-fi",
		"wifi",
		"wlan",
		"wireless",
		"ethernet",
		"lan",
		"en0",
		"eth",
	}
)

// LANIPCandidate menyimpan satu kandidat IPv4 LAN beserta skor prioritas adapter.
type LANIPCandidate struct {
	IP             string `json:"ip"`
	InterfaceName  string `json:"interfaceName"`
	PrivateRFC1918 bool   `json:"privateRfc1918"`
	Virtual        bool   `json:"virtual"`
	Score          int    `json:"score"`
}

// LANInterfaceSnapshot adalah representasi ringan satu antarmuka jaringan untuk ranking deterministik.
type LANInterfaceSnapshot struct {
	Name  string
	Flags net.Flags
	IPs   []string
}

// ValidateLANIPv4 memvalidasi bahwa raw adalah alamat IPv4 kanonis non-loopback/non-APIPA/non-broadcast.
func ValidateLANIPv4(raw string) (string, error) {
	ip4, err := validateLANIPv4Parsed(raw)
	if err != nil {
		return "", err
	}
	return ip4.String(), nil
}

func validateLANIPv4Parsed(raw string) (net.IP, error) {
	if raw == "" {
		return nil, errors.New("alamat IPv4 LAN tidak boleh kosong")
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return nil, fmt.Errorf("alamat IPv4 LAN %q mengandung whitespace atau karakter kontrol", raw)
		}
	}
	if strings.Contains(raw, ":") {
		return nil, fmt.Errorf("alamat %q bukan IPv4 kanonis", raw)
	}

	parsed := net.ParseIP(raw)
	if parsed == nil {
		return nil, fmt.Errorf("alamat IPv4 LAN %q tidak valid", raw)
	}
	ip4 := parsed.To4()
	if ip4 == nil {
		return nil, fmt.Errorf("alamat %q bukan IPv4", raw)
	}
	if ip4.String() != raw {
		return nil, fmt.Errorf("alamat IPv4 LAN %q harus dalam format kanonis tanpa nol di depan", raw)
	}
	if ip4.IsLoopback() {
		return nil, fmt.Errorf("alamat loopback %q tidak dapat digunakan sebagai IP LAN", raw)
	}
	if ip4.IsUnspecified() || ip4[0] == 0 {
		return nil, fmt.Errorf("alamat unspecified/0.0.0.0/8 %q tidak dapat digunakan sebagai IP LAN", raw)
	}
	if ip4.IsMulticast() || ip4.IsLinkLocalMulticast() {
		return nil, fmt.Errorf("alamat multicast %q tidak dapat digunakan sebagai IP LAN", raw)
	}
	if ip4.IsLinkLocalUnicast() {
		return nil, fmt.Errorf("alamat link-local/APIPA %q tidak dapat digunakan sebagai IP LAN", raw)
	}
	if ip4.Equal(net.IPv4bcast) || ip4[0] >= 240 {
		return nil, fmt.Errorf("alamat reserved/broadcast %q tidak dapat digunakan sebagai IP LAN", raw)
	}
	return ip4, nil
}

// IsRFC1918IPv4 memeriksa apakah ip berada dalam blok privat RFC 1918 (10/8, 172.16/12, 192.168/16).
func IsRFC1918IPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	if ip4[0] == 10 {
		return true
	}
	if ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31 {
		return true
	}
	return ip4[0] == 192 && ip4[1] == 168
}

// IsVirtualAdapterName mendeteksi nama antarmuka jaringan virtual, tunnel VPN, atau loopback.
func IsVirtualAdapterName(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range virtualAdapterKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// IsPreferredPhysicalAdapterName mendeteksi nama adapter fisik Wi-Fi atau Ethernet.
func IsPreferredPhysicalAdapterName(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range preferredPhysicalAdapterKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// RankLANIPv4Candidates menyaring dan mengurutkan kandidat IPv4 LAN secara deterministik.
func RankLANIPv4Candidates(ifaces []LANInterfaceSnapshot) []LANIPCandidate {
	bestByIP := make(map[string]LANIPCandidate)

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		virtual := (iface.Flags&net.FlagPointToPoint != 0) || IsVirtualAdapterName(iface.Name)
		preferred := !virtual && IsPreferredPhysicalAdapterName(iface.Name)

		for _, rawIP := range iface.IPs {
			ip4, err := validateLANIPv4Parsed(rawIP)
			if err != nil {
				continue
			}
			canonical := ip4.String()
			rfc1918 := IsRFC1918IPv4(ip4)

			score := 0
			switch {
			case ip4[0] == 192 && ip4[1] == 168:
				score += 120
			case ip4[0] == 10:
				score += 110
			case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31:
				score += 100
			}
			if virtual {
				score -= 200
			} else if preferred {
				score += 50
			}

			cand := LANIPCandidate{
				IP:             canonical,
				InterfaceName:  iface.Name,
				PrivateRFC1918: rfc1918,
				Virtual:        virtual,
				Score:          score,
			}

			existing, exists := bestByIP[canonical]
			if !exists ||
				cand.Score > existing.Score ||
				(cand.Score == existing.Score && cand.InterfaceName < existing.InterfaceName) {
				bestByIP[canonical] = cand
			}
		}
	}

	if len(bestByIP) == 0 {
		return []LANIPCandidate{}
	}

	hasNonVirtual := false
	for _, cand := range bestByIP {
		if !cand.Virtual {
			hasNonVirtual = true
			break
		}
	}

	result := make([]LANIPCandidate, 0, len(bestByIP))
	for _, cand := range bestByIP {
		if hasNonVirtual && cand.Virtual {
			continue
		}
		result = append(result, cand)
	}

	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.PrivateRFC1918 != b.PrivateRFC1918 {
			return a.PrivateRFC1918
		}
		if a.IP != b.IP {
			return a.IP < b.IP
		}
		return a.InterfaceName < b.InterfaceName
	})

	return result
}

// DetectLANIPv4Candidates membaca antarmuka jaringan sistem dan mengembalikan kandidat IPv4 LAN terurut.
func DetectLANIPv4Candidates() ([]LANIPCandidate, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("gagal membaca daftar antarmuka jaringan: %w", err)
	}

	snapshots := make([]LANInterfaceSnapshot, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}

		ips := make([]string, 0, len(addrs))
		for _, addr := range addrs {
			switch v := addr.(type) {
			case *net.IPNet:
				if v.IP != nil {
					ips = append(ips, v.IP.String())
				}
			case *net.IPAddr:
				if v.IP != nil {
					ips = append(ips, v.IP.String())
				}
			}
		}

		snapshots = append(snapshots, LANInterfaceSnapshot{
			Name:  iface.Name,
			Flags: iface.Flags,
			IPs:   ips,
		})
	}

	return RankLANIPv4Candidates(snapshots), nil
}

// DetectPrimaryLANIPv4 mengembalikan IPv4 LAN prioritas tertinggi beserta seluruh kandidatnya.
func DetectPrimaryLANIPv4() (string, []LANIPCandidate, error) {
	candidates, err := DetectLANIPv4Candidates()
	if err != nil {
		return "", nil, err
	}
	if len(candidates) == 0 {
		return "", []LANIPCandidate{}, ErrNoLANIPv4
	}
	return candidates[0].IP, candidates, nil
}

// BuildSSLIPDomain membentuk domain <label>.<ipv4>.sslip.io yang aman untuk Nginx dan sertifikat TLS.
func BuildSSLIPDomain(projectSlugOrDomain, ipv4 string) (string, error) {
	validIP, err := ValidateLANIPv4(ipv4)
	if err != nil {
		return "", fmt.Errorf("IPv4 tidak valid untuk domain sslip.io: %w", err)
	}

	cleaned := strings.TrimSpace(projectSlugOrDomain)
	for _, r := range cleaned {
		if unicode.IsSpace(r) || r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("nama domain proyek %q mengandung whitespace atau karakter kontrol", projectSlugOrDomain)
		}
	}
	if strings.ContainsAny(cleaned, ";{}\"'/\\$#") {
		return "", fmt.Errorf("nama domain proyek %q mengandung karakter sintaks tidak aman", projectSlugOrDomain)
	}

	cleaned = strings.ToLower(cleaned)
	cleaned = strings.TrimSuffix(cleaned, ".test")
	if cleaned == "" {
		return "", errors.New("label proyek untuk domain sslip.io tidak boleh kosong")
	}

	labels := strings.Split(cleaned, ".")
	for _, label := range labels {
		if !sslipLabelPattern.MatchString(label) {
			return "", fmt.Errorf("label %q pada domain %q tidak valid untuk sslip.io", label, projectSlugOrDomain)
		}
	}

	domain := cleaned + "." + validIP + sslipSuffix
	if len(domain) > maxSSLIPDomainLength {
		return "", fmt.Errorf("domain sslip.io melebihi batas panjang %d karakter", maxSSLIPDomainLength)
	}
	return domain, nil
}
