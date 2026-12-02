package main

import (
	"context"
	"net"
	"sort"
	"strconv"
	"time"
)

// foundDevice is a miIO device that answered the hello broadcast.
type foundDevice struct {
	IP    string
	DID   uint32
	Stamp uint32
}

// broadcastTargets are the addresses a hello is sent to: the broadcast
// address of every private IPv4 network of an interface that is up (not
// loopback), and 255.255.255.255.
func broadcastTargets(port int) []*net.UDPAddr {
	out := []*net.UDPAddr{{IP: net.IPv4bcast, Port: port}}
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil || !n.IP.IsPrivate() {
				continue
			}
			ip, mask := n.IP.To4(), n.Mask
			if len(mask) != 4 {
				continue
			}
			bc := make(net.IP, 4)
			for i := range bc {
				bc[i] = ip[i] | ^mask[i]
			}
			out = append(out, &net.UDPAddr{IP: bc, Port: port})
		}
	}
	return out
}

// helloScan sends the miIO hello to every target and collects the answers
// for wait. Duplicates (same IP and ID) are merged; the result is sorted by IP.
func helloScan(ctx context.Context, targets []*net.UDPAddr, wait time.Duration) ([]foundDevice, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero}) // Go sets SO_BROADCAST on UDP sockets
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	for _, t := range targets {
		_, _ = conn.WriteToUDP(helloPacket(), t) // an unreachable network is not an error of the others
	}
	// Some networks lose a datagram: say hello a second time halfway.
	second := time.AfterFunc(wait/2, func() {
		for _, t := range targets {
			_, _ = conn.WriteToUDP(helloPacket(), t)
		}
	})
	defer second.Stop()
	_ = conn.SetReadDeadline(time.Now().Add(wait))
	seen := map[string]foundDevice{}
	buf := make([]byte, 512)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		// A hello answer is the 32-byte header; the checksum field is not
		// checked (it holds zeros or the token).
		p, derr := decode(token{}, buf[:n])
		if derr != nil || !p.hello || p.deviceID == 0 {
			continue
		}
		seen[from.IP.String()+"/"+strconv.FormatUint(uint64(p.deviceID), 10)] = foundDevice{IP: from.IP.String(), DID: p.deviceID, Stamp: p.stamp}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]foundDevice, 0, len(seen))
	for _, d := range seen {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IP != out[j].IP {
			return ipLess(out[i].IP, out[j].IP)
		}
		return out[i].DID < out[j].DID
	})
	return out, nil
}

// ipLess orders IPv4 addresses numerically.
func ipLess(a, b string) bool {
	x, y := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if x == nil || y == nil {
		return a < b
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}
