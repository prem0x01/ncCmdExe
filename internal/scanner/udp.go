package scanner

import (
	"net"
	"strconv"
	"time"
)

// CommonUDPPorts are scanned when no ports are given. A closed UDP port only
// shows through an ICMP error, which most systems send about once a second, so
// scanning a long range takes long and is unreliable.
const CommonUDPPorts = "53,67,69,123,137,161,500,514,1194,1900,3478,4500,5353,11211,51820"

// StateNoReply is a UDP port that stayed silent. The service may have ignored
// the probe, or a firewall may have dropped it; there is no telling which.
const StateNoReply = "open|filtered"

const udpTries = 3

var udpServices = map[int]string{
	53: "dns", 67: "dhcp", 69: "tftp", 123: "ntp", 137: "netbios-ns", 161: "snmp", 500: "ipsec-ike",
	514: "syslog", 1194: "openvpn", 1900: "upnp", 3478: "stun", 4500: "ipsec-nat", 5353: "mdns",
	11211: "memcached", 51820: "wireguard",
}

// udpProbes are harmless questions in the language of the usual service, since
// most services ignore anything else.
var udpProbes = map[int]string{
	// The name servers of the root zone.
	53: "\x4e\x43\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x01",
	// What time is it? (NTPv3 client)
	123: "\x1b" + string(make([]byte, 47)),
	// Node status of "*".
	137: "\x4e\x43\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x20CKAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA\x00\x00\x21\x00\x01",
	// SNMPv3 engine discovery; needs no community name.
	161: "\x30\x3a\x02\x01\x03\x30\x0f\x02\x02\x4a\x69\x02\x03\x00\xff\xe3\x04\x01\x04\x02\x01\x03" +
		"\x04\x10\x30\x0e\x04\x00\x02\x01\x00\x02\x01\x00\x04\x00\x04\x00\x04\x00" +
		"\x30\x12\x04\x00\x04\x00\xa0\x0c\x02\x02\x37\xf0\x02\x01\x00\x02\x01\x00\x30\x00",
	1900: "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: ssdp:all\r\n\r\n",
	// STUN binding request.
	3478: "\x00\x01\x00\x00\x21\x12\xa4\x42ncCmdExeScan",
	// Which services are there? (_services._dns-sd._udp.local PTR)
	5353:  "\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x09_services\x07_dns-sd\x04_udp\x05local\x00\x00\x0c\x00\x01",
	11211: "\x00\x01\x00\x00\x00\x01\x00\x00version\r\n",
}

// probeUDP asks a UDP port a question and classifies it: "open" (it answered),
// "closed" (the host said nothing listens there), StateNoReply, or "filtered"
// (nothing could be sent at all).
func (s *Scanner) probeUDP(host string, port int) (state string, rtt time.Duration) {
	start := time.Now()
	conn, err := net.DialTimeout("udp"+s.family, net.JoinHostPort(host, strconv.Itoa(port)), s.timeout)
	if err != nil {
		return "filtered", time.Since(start)
	}
	defer conn.Close()

	probe := udpProbes[port]
	if probe == "" {
		probe = "\r\n"
	}
	buf := make([]byte, 2048)
	// Repeated because datagrams get lost and ICMP errors are rationed.
	for range udpTries {
		sentAt := time.Now()
		_, err := conn.Write([]byte(probe))
		if err == nil {
			conn.SetReadDeadline(sentAt.Add(s.timeout / udpTries)) //nolint:errcheck
			_, err = conn.Read(buf)
		}
		switch {
		case err == nil:
			return "open", time.Since(sentAt)
		case isRefused(err):
			return "closed", time.Since(sentAt)
		case !isTimeout(err):
			return "filtered", time.Since(start) // no route, not permitted, ...
		}
	}
	return StateNoReply, time.Since(start)
}
