package scanner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/lipgloss"
)

// The terminal's own colours, readable on light and dark backgrounds alike.
var (
	scanStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("3")).
			Bold(true)

	openStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("2"))

	closedStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("1"))

	infoStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("6"))

	errorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("1"))

	warningStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("3"))
)

type ScanType int

const (
	TCPScan ScanType = iota
	UDPScan
	SYNScan // needs root privilege
	CoonectScan
)

type Scanner struct {
	timeout        time.Duration
	verbose        bool
	version        bool
	maxWorkers     int
	scanType       ScanType
	userAgent      string
	skipHostDomain bool
	outputFormat   string
	rateLimit      time.Duration
	retries        int
	proxyURL       string
	family         string
}

type ScannerConfig struct {
	Timeout        time.Duration
	Verbose        bool
	Version        bool
	MaxWorkers     int
	ScanType       ScanType
	UserAgent      string
	SKipHostDomain bool
	OutputFormat   string
	RateLimit      time.Duration
	Retries        int
	ProxyURL       string
	Family         string // "4" or "6": only that IP version
}

func New(config ScannerConfig) *Scanner {
	if config.Timeout == 0 {
		config.Timeout = 3 * time.Second
	}
	if config.MaxWorkers == 0 {
		config.MaxWorkers = 100
	}
	if config.UserAgent == "" {
		config.UserAgent = "Net-CMD-EXE/1.0"
	}
	if config.Retries == 0 {
		config.Retries = 1
	}

	if config.OutputFormat == "json" {
		config.Verbose = false // keep stdout clean for the JSON document
	}

	return &Scanner{
		timeout:        config.Timeout,
		verbose:        config.Verbose,
		version:        config.Version,
		maxWorkers:     config.MaxWorkers,
		scanType:       config.ScanType,
		userAgent:      config.UserAgent,
		skipHostDomain: config.SKipHostDomain,
		outputFormat:   config.OutputFormat,
		rateLimit:      config.RateLimit,
		retries:        config.Retries,
		proxyURL:       config.ProxyURL,
		family:         config.Family,
	}
}

type ScanResult struct {
	Host            string            `json:"host"`
	Port            int               `json:"port"`
	Protocol        string            `json:"protocol"`
	Service         string            `json:"service"`
	Version         string            `json:"version,omitempty"`
	Banner          string            `json:"banner,omitempty"`
	Open            bool              `json:"open"`
	Filtered        bool              `json:"filtered,omitempty"`
	State           string            `json:"state"`
	ResponseTime    time.Duration     `json:"response_time"`
	SSL             *SSLInfo          `json:"ssl,omitempty"`
	HTTP            *HTTPInfo         `json:"http,omitempty"`
	Vulnerabilities []string          `json:"vulnerabilities,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	Timestamp       time.Time         `json:"timestamp"`
}

type SSLInfo struct {
	Version     string    `json:"version"`
	Cipher      string    `json:"cipher"`
	Issuer      string    `json:"issuer"`
	Subject     string    `json:"subject"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	Fingerprint string    `json:"fingerprint"`
}

type HTTPInfo struct {
	StatusCode int               `json:"status_code"`
	Server     string            `json:"server"`
	Title      string            `json:"title"`
	Headers    map[string]string `json:"headers"`
	Redirects  []string          `json:"redirects,omitempty"`
}

type HostScanResult struct {
	Host          string        `json:"host"`
	IsAlive       bool          `json:"is_alive"`
	OpenPorts     []ScanResult  `json:"open_ports"`
	ClosedPorts   []ScanResult  `json:"closed_ports,omitempty"`
	FilteredPorts []ScanResult  `json:"filtered_ports,omitempty"`
	ScanTime      time.Duration `json:"scan_time"`
	Timestamp     time.Time     `json:"timestamp"`
	OS            *OSInfo       `json:"os,omitempty"`
}

type OSInfo struct {
	Name       string  `json:"name"`
	Version    string  `json:"version"`
	Confidence float64 `json:"confidence"`
	Details    string  `json:"details"`
}

func (s *Scanner) ScanHost(host, portRange string) (*HostScanResult, error) {
	start := time.Now()

	if s.verbose {
		fmt.Println(scanStyle.Render(fmt.Sprintf("Starting scan of  %s.....", host)))
	}

	if !s.skipHostDomain && !s.isHostAlive(host) {
		if s.verbose {
			fmt.Println(warningStyle.Render(fmt.Sprintf("Host %s is down", host)))
		}
		return &HostScanResult{
			Host:      host,
			IsAlive:   false,
			Timestamp: time.Now(),
			ScanTime:  time.Since(start),
		}, nil
	}
	ports, err := s.parsePorts(portRange)
	if err != nil {
		return nil, fmt.Errorf("Failed to parse port range: %w", err)
	}

	resilts := s.scanPorts(host, ports)

	hostResult := &HostScanResult{
		Host:      host,
		IsAlive:   true,
		Timestamp: time.Now(),
		ScanTime:  time.Since(start),
	}

	for _, result := range resilts {
		if result.Open {
			hostResult.OpenPorts = append(hostResult.OpenPorts, result)
		} else if result.Filtered {
			hostResult.FilteredPorts = append(hostResult.FilteredPorts, result)
		} else {
			hostResult.ClosedPorts = append(hostResult.ClosedPorts, result)
		}
	}

	sort.Slice(hostResult.OpenPorts, func(i, j int) bool {
		return hostResult.OpenPorts[i].Port < hostResult.OpenPorts[j].Port
	})

	if len(hostResult.OpenPorts) > 0 {
		hostResult.OS = s.detectOS(host, hostResult.OpenPorts)
	}

	if s.outputFormat != "json" {
		s.displayResults(hostResult)
	}
	return hostResult, nil
}

func (s *Scanner) ScanRange(ipRange, portRange string) ([]*HostScanResult, error) {
	if s.outputFormat != "json" {
		fmt.Println(scanStyle.Render(fmt.Sprintf("Scanning range %s...", ipRange)))
	}

	ips, err := parseIPRange(ipRange)
	if err != nil {
		return nil, err
	}

	var results []*HostScanResult
	var mu sync.Mutex
	var wg sync.WaitGroup

	sem := make(chan struct{}, s.maxWorkers)

	for _, ip := range ips {
		wg.Add(1)
		go func(host string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			res, err := s.ScanHost(host, portRange)
			if err == nil {
				mu.Lock()
				results = append(results, res)
				mu.Unlock()
			} else if s.verbose {
				fmt.Println(errorStyle.Render(fmt.Sprintf("Error scannig host %s: %v", host, err)))
			}
		}(ip)
	}

	wg.Wait()
	sort.Slice(results, func(i, j int) bool { return results[i].Host < results[j].Host })
	return results, nil
}

func (s *Scanner) parsePorts(portRange string) ([]int, error) {
	var ports []int

	if strings.Contains(portRange, "-") {
		parts := strings.Split(portRange, "-")
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid port range %q — expected format START-END", portRange)
		}
		start, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil {
			return nil, fmt.Errorf("invalid start port %q: %w", parts[0], err)
		}
		end, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil {
			return nil, fmt.Errorf("invalid end port %q: %w", parts[1], err)
		}
		if start > end {
			return nil, fmt.Errorf("invalid port range %q — start %d is after end %d", portRange, start, end)
		}
		for i := start; i <= end; i++ {
			ports = append(ports, i)
		}
	} else if strings.Contains(portRange, ",") {
		parts := strings.Split(portRange, ",")
		for _, part := range parts {
			port, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil {
				return nil, fmt.Errorf("invalid port %q: %w", part, err)
			}
			ports = append(ports, port)
		}
	} else {
		port, err := strconv.Atoi(strings.TrimSpace(portRange))
		if err != nil {
			return nil, fmt.Errorf("invalid port %q: %w", portRange, err)
		}
		ports = append(ports, port)
	}

	return ports, nil
}

func (s *Scanner) scanPorts(host string, ports []int) []ScanResult {
	var results []ScanResult
	var mu sync.Mutex
	var wg sync.WaitGroup

	sem := make(chan struct{}, s.maxWorkers)

	for _, port := range ports {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			proto, probe, service := "tcp", s.probePort, s.getServiceName(p)
			if s.scanType == UDPScan {
				proto, probe, service = "udp", s.probeUDP, udpServices[p]
				if service == "" {
					service = "unknown"
				}
			}
			state, rtt := probe(host, p)
			open := state == "open"

			result := ScanResult{
				Host:         host,
				Port:         p,
				Protocol:     proto,
				Service:      service,
				Open:         open,
				Filtered:     state == "filtered" || state == StateNoReply,
				State:        state,
				ResponseTime: rtt,
				Timestamp:    time.Now(),
			}

			if open {
				if s.version && proto == "tcp" {
					result.Version = s.detectVersion(host, p)
				}
			}

			mu.Lock()
			results = append(results, result)
			mu.Unlock()

			if s.verbose {
				stateStyle := closedStyle
				symbol := "X"
				if open {
					stateStyle = openStyle
					symbol = "✔️"
				} else if result.Filtered {
					stateStyle = warningStyle
					symbol = "?"
				}
				fmt.Printf("%s %d/%s\n", stateStyle.Render(symbol), p, proto)
			}
		}(port)
	}

	wg.Wait()
	sort.Slice(results, func(i, j int) bool { return results[i].Port < results[j].Port })
	return results
}

// probePort dials host:port and classifies it: "open" (connected), "closed"
// (actively refused/reset, so something answered) or "filtered" (timed out or
// unreachable). rtt is always the measured elapsed time.
func (s *Scanner) probePort(host string, port int) (state string, rtt time.Duration) {
	start := time.Now()
	conn, err := net.DialTimeout("tcp"+s.family, net.JoinHostPort(host, strconv.Itoa(port)), s.timeout)
	rtt = time.Since(start)
	switch {
	case err == nil:
		conn.Close()
		return "open", rtt
	case isTimeout(err):
		return "filtered", rtt
	case isRefused(err):
		return "closed", rtt
	default:
		return "filtered", rtt // no route, network unreachable, ...
	}
}

// isPortOpen is kept for callers that only need the open/closed result.
func (s *Scanner) isPortOpen(host string, port int) bool {
	state, _ := s.probePort(host, port)
	return state == "open"
}

func (s *Scanner) isHostAlive(host string) bool {
	// A bare host with no port is not a valid dial target, so probe a few
	// common ports in parallel. A successful connect OR a "connection refused"
	// both prove the host is up; only timeouts everywhere (no route /
	// filtered) mean down. Returns as soon as any probe shows the host alive.
	probes := []int{80, 443, 22, 3389, 445}
	alive := make(chan bool, len(probes))
	for _, p := range probes {
		go func(p int) {
			state, _ := s.probePort(host, p)
			alive <- state == "open" || state == "closed"
		}(p)
	}
	for range probes {
		if <-alive {
			return true
		}
	}
	return false
}

// isRefused reports a connection actively refused or reset by the target.
// Windows reports these as WSAECONNREFUSED (10061) / WSAECONNRESET (10054),
// which syscall.ECONNREFUSED does not match there, so fall back to the text.
func isRefused(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "refused") || strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "forcibly closed")
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func (s *Scanner) getServiceName(port int) string {
	services := map[int]string{
		21:   "ftp",
		22:   "ssh",
		23:   "telnet",
		25:   "smtp",
		53:   "dns",
		80:   "http",
		110:  "pop3",
		135:  "msrpc",
		139:  "netbios-ssn",
		143:  "imap",
		443:  "https",
		993:  "imaps",
		995:  "pop3s",
		1433: "ms-sql-s",
		1521: "oracle",
		3306: "mysql",
		3389: "ms-wbt-server",
		5432: "postgresql",
		5900: "vnc",
		6379: "redis",
		8080: "http-proxy",
		9200: "elasticsearch",
	}

	if service, exists := services[port]; exists {
		return service
	}
	return "unknown"
}

// OpenPorts probes the given ports (e.g. "22,80,443" or "1-1000") and returns
// the open ones in ascending order. It prints nothing and skips host-alive
// detection, which makes it suitable for a netcat -z style check.
func (s *Scanner) OpenPorts(host, portRange string) ([]int, error) {
	results, err := s.Check(host, portRange)
	if err != nil {
		return nil, err
	}
	var open []int
	for _, r := range results {
		if r.Open {
			open = append(open, r.Port)
		}
	}
	return open, nil
}

// Check probes the given ports and returns every result in port order. Like
// OpenPorts it prints nothing and skips host-alive detection.
func (s *Scanner) Check(host, portRange string) ([]ScanResult, error) {
	ports, err := s.parsePorts(portRange)
	if err != nil {
		return nil, fmt.Errorf("parse ports: %w", err)
	}
	return s.scanPorts(host, ports), nil
}

func (s *Scanner) ScanHostWithResults(host, portRange string) []ScanResult {
	return s.ScanLive(context.Background(), host, portRange, nil)
}

// ScanLive scans host and calls onPort after every probe with the number of
// ports done, the total, and the result if that port was open (else nil).
// onPort calls never overlap. Cancelling ctx skips the remaining ports.
func (s *Scanner) ScanLive(ctx context.Context, host, portRange string, onPort func(done, total int, open *ScanResult)) []ScanResult {
	ports, err := s.parsePorts(portRange)
	if err != nil {
		return nil
	}
	var results []ScanResult
	var mu sync.Mutex
	var wg sync.WaitGroup

	done := 0
	finish := func(open *ScanResult) {
		mu.Lock()
		defer mu.Unlock()
		done++
		if open != nil {
			results = append(results, *open)
		}
		if onPort != nil {
			onPort(done, len(ports), open)
		}
	}

	sem := make(chan struct{}, max(s.maxWorkers, 1))

	for _, port := range ports {
		sem <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			defer func() { <-sem }()

			var open *ScanResult
			defer func() { finish(open) }()
			if s.isPortOpen(host, p) {
				service := s.getServiceName(p)
				version := ""
				if s.version {
					version = s.detectVersion(host, p)
				}

				open = &ScanResult{Port: p, Service: service, Version: version, Open: true}
			}
		}(port)
	}

	wg.Wait()
	return results
}

func (s *Scanner) detectVersion(host string, port int) string {
	conn, err := net.DialTimeout("tcp"+s.family, net.JoinHostPort(host, strconv.Itoa(port)), s.timeout)
	if err != nil {
		return ""
	}

	defer conn.Close()

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))

	buffer := make([]byte, 1024)
	n, err := conn.Read(buffer)
	if err != nil {
		return ""
	}

	banner := strings.TrimSpace(string(buffer[:n]))
	if len(banner) > 50 {
		banner = banner[:50] + "..."
	}

	return fmt.Sprintf("(%s)", banner)
}

func (s *Scanner) detectOS(host string, openPorts []ScanResult) *OSInfo {
	for _, port := range openPorts {
		if port.Port == 445 || port.Port == 135 {
			return &OSInfo{
				Name:       "Windows",
				Version:    "10/11",
				Confidence: 0.8,
				Details:    "Based on SMB and RPC port",
			}
		}
		if port.Port == 22 || port.Port == 111 {
			return &OSInfo{
				Name:       "Linux",
				Version:    "Unknown",
				Confidence: 0.7,
				Details:    "Based on SSH/NFS",
			}
		}
	}
	return &OSInfo{
		Name:       "Unknown",
		Version:    "N/A",
		Confidence: 0.3,
		Details:    "Could not identify OS",
	}
}

func parseIPRange(ipRange string) ([]string, error) {
	parts := strings.Split(ipRange, "-")
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid IP range: expected format 'startIP-endIP'")
	}

	startIP := net.ParseIP(parts[0]).To4()
	endIP := net.ParseIP(parts[1]).To4()
	if startIP == nil || endIP == nil {
		return nil, fmt.Errorf("invalid IP address in range")
	}

	var ips []string
	for ip := startIP; !ip.Equal(endIP); ip = nextIP(ip) {
		ips = append(ips, ip.String())
	}
	ips = append(ips, endIP.String())
	return ips, nil
}

func nextIP(ip net.IP) net.IP {
	ip = ip.To4()
	result := make(net.IP, len(ip))
	copy(result, ip)
	for i := len(result) - 1; i >= 0; i-- {
		result[i]++
		if result[i] != 0 {
			break
		}
	}
	return result
}

func (s *Scanner) displayResults(result *HostScanResult) {
	fmt.Println()
	fmt.Println(scanStyle.Render(fmt.Sprintf("Scan Results for %s", result.Host)))
	fmt.Println(infoStyle.Render(fmt.Sprintf("Scan Time: %v", result.ScanTime)))
	if result.OS != nil {
		fmt.Println(warningStyle.Render(fmt.Sprintf("OS Detected: %s (%s) - Confidence: %.2f",
			result.OS.Name, result.OS.Version, result.OS.Confidence)))
	}

	printPorts := func(ports []ScanResult, label string, style lipgloss.Style) {
		if len(ports) == 0 {
			return
		}
		fmt.Println(style.Render(fmt.Sprintf("\n[%s]", label)))
		for _, port := range ports {
			fmt.Printf("%s %d/%s %s\n",
				style.Render("•"),
				port.Port,
				port.Protocol,
				infoStyle.Render(port.Service))
		}
	}

	printPorts(result.OpenPorts, "Open Ports", openStyle)
	printPorts(result.ClosedPorts, "Closed Ports", closedStyle)
	filtered := "Filtered Ports"
	if s.scanType == UDPScan {
		filtered = "No reply (may be open, or blocked by a firewall)"
	}
	printPorts(result.FilteredPorts, filtered, warningStyle)

	fmt.Println()
}
