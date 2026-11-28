package sysstat

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// LibreHardwareMonitor (free, Windows) reads GPU temperature and power,
// which Windows itself does not report. With its web server on (Options →
// Remote Web Server → Run) it serves its sensor tree as JSON.

// lhmURL is LibreHardwareMonitor's default web server address.
var lhmURL = "http://127.0.0.1:8085/data.json"

type lhmNode struct {
	Text     string    `json:"Text"`
	Value    string    `json:"Value"`
	Children []lhmNode `json:"Children"`
}

// lhmReader fetches LibreHardwareMonitor's sensors, backing off after a
// failure so a missing server costs nothing.
type lhmReader struct {
	client  http.Client
	retryAt time.Time
}

// read returns temperature and power by GPU name, or nil.
func (l *lhmReader) read() map[string]GPU {
	if time.Now().Before(l.retryAt) {
		return nil
	}
	l.client.Timeout = 300 * time.Millisecond
	resp, err := l.client.Get(lhmURL)
	if err != nil {
		l.retryAt = time.Now().Add(30 * time.Second)
		return nil
	}
	defer resp.Body.Close()
	var root lhmNode
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&root) != nil {
		l.retryAt = time.Now().Add(30 * time.Second)
		return nil
	}
	return lhmGPUs(root)
}

// lhmGPUs finds GPU hardware nodes (by name) and their temperature and
// power sensors. The tree is machine → hardware → sensor group → sensor.
func lhmGPUs(root lhmNode) map[string]GPU {
	out := map[string]GPU{}
	var walk func(n lhmNode)
	walk = func(n lhmNode) {
		if isGPUName(n.Text) {
			g := newGPU(n.Text)
			for _, group := range n.Children {
				switch strings.ToLower(group.Text) {
				case "temperatures":
					g.TempC = pickSensor(group.Children, "gpu core", "gpu hot spot")
				case "powers":
					g.PowerW = pickSensor(group.Children, "gpu package", "gpu core", "gpu ppt")
				}
			}
			if g.TempC >= 0 || g.PowerW >= 0 {
				out[n.Text] = g
			}
			return
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	return out
}

func isGPUName(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "radeon") || strings.Contains(l, "geforce") || strings.Contains(l, "nvidia") ||
		strings.Contains(l, "rtx") || strings.Contains(l, "intel arc") || strings.Contains(l, "graphics")
}

// pickSensor returns the value of the first sensor whose name starts with
// one of the preferred names, else the first sensor, or -1.
func pickSensor(sensors []lhmNode, prefer ...string) float64 {
	for _, p := range prefer {
		for _, s := range sensors {
			if strings.HasPrefix(strings.ToLower(s.Text), p) {
				if v, ok := parseLHMValue(s.Value); ok {
					return v
				}
			}
		}
	}
	for _, s := range sensors {
		if v, ok := parseLHMValue(s.Value); ok {
			return v
		}
	}
	return -1
}

// parseLHMValue reads "81.0 °C" or "92,3 W" (the decimal sign follows the
// system's language).
func parseLHMValue(s string) (float64, bool) {
	f := strings.Fields(strings.ReplaceAll(s, ",", "."))
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	return v, err == nil
}

// mergeLHM fills in temperature and power from LibreHardwareMonitor,
// matching GPUs by name.
func mergeLHM(gpus []GPU, lhm map[string]GPU) []GPU {
	for i := range gpus {
		for name, l := range lhm {
			if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(gpus[i].Name)) {
				if l.TempC >= 0 {
					gpus[i].TempC = l.TempC
				}
				if l.PowerW >= 0 {
					gpus[i].PowerW = l.PowerW
				}
			}
		}
	}
	return gpus
}
