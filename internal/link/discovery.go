package link

import (
	"encoding/json"
	"net"
	"time"

	"omnikvm/internal/wire"
)

const discoveryTTL = 7 * time.Second

type seenPeer struct {
	Peer
	at time.Time
}

type beacon struct {
	Protocol, ID, Role, Name, OS string
}

func lan(ip net.IP) bool {
	return ip.To4() != nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

func broadcasts() []*net.UDPAddr {
	var out []*net.UDPAddr
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			a, ok := addr.(*net.IPNet)
			if !ok || !lan(a.IP) || len(a.Mask) != 4 {
				continue
			}
			ones, _ := a.Mask.Size()
			if ones < 8 || ones >= 31 {
				continue
			}
			ip := append(net.IP(nil), a.IP.To4()...)
			for i := range ip {
				ip[i] |= ^a.Mask[i]
			}
			if lan(ip) {
				out = append(out, &net.UDPAddr{IP: ip, Port: discoveryPort})
			}
		}
	}
	return out
}

func (n *Node) announce(r *run) {
	defer r.tasks.Done()
	d := n.Local()
	data, _ := json.Marshal(beacon{protocol, d.ID, r.role, d.Name, d.OS})
	timer := time.NewTicker(1500 * time.Millisecond)
	defer timer.Stop()
	for {
		for _, addr := range broadcasts() {
			_, _ = r.udp.WriteToUDP(data, addr)
		}
		select {
		case <-r.ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (n *Node) scan(r *run) {
	defer r.tasks.Done()
	buf := make([]byte, 1024)
	for {
		count, src, err := r.udp.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-r.ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}
		if !lan(src.IP) || count >= len(buf) {
			continue
		}
		var b beacon
		if json.Unmarshal(buf[:count], &b) != nil || b.Protocol != protocol || !validID(b.ID) || b.ID == n.id || !validRole(b.Role) || b.Role == r.role || len(b.Name) > 256 || len(b.OS) > 32 {
			continue
		}
		now := time.Now()
		n.mu.Lock()
		for id, p := range r.nearby {
			if now.Sub(p.at) > discoveryTTL {
				delete(r.nearby, id)
			}
		}
		if _, ok := r.nearby[b.ID]; ok || len(r.nearby) < 64 {
			r.nearby[b.ID] = seenPeer{Peer{Device: wire.Device{ID: b.ID, Name: b.Name, OS: b.OS}, Address: src.IP.String(), Status: "nearby"}, now}
		}
		n.mu.Unlock()
	}
}

// Scanning indicates a running discovery socket. It does not imply that
// broadcasts reach peers through the local firewall or access point.
func (n *Node) Scanning() bool {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.r != nil && n.r.udp != nil
}
