package sysstat

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

const lhmSample = `{"Text":"Sensor","Children":[{"Text":"MY-LAPTOP","Children":[
 {"Text":"AMD Ryzen 9 6900HS","Children":[{"Text":"Temperatures","Children":[{"Text":"Core (Tctl/Tdie)","Value":"88,5 °C"}]}]},
 {"Text":"AMD Radeon RX 6800S","Children":[
   {"Text":"Temperatures","Children":[{"Text":"GPU Hot Spot","Value":"95.0 °C"},{"Text":"GPU Core","Value":"81.0 °C"}]},
   {"Text":"Powers","Children":[{"Text":"GPU Package","Value":"92.3 W"}]},
   {"Text":"Load","Children":[{"Text":"GPU Core","Value":"97.0 %"}]}]},
 {"Text":"AMD Radeon(TM) Graphics","Children":[{"Text":"Temperatures","Children":[{"Text":"GPU Core","Value":"70.0 °C"}]}]}
]}]}`

func TestLHMMerge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(lhmSample)) }))
	defer srv.Close()
	old := lhmURL
	lhmURL = srv.URL
	defer func() { lhmURL = old }()

	var l lhmReader
	gpus := mergeLHM([]GPU{newGPU("AMD Radeon RX 6800S"), newGPU("AMD Radeon(TM) Graphics")}, l.read())
	if g := gpus[0]; g.TempC != 81 || g.PowerW != 92.3 {
		t.Errorf("dedicated GPU %+v: want 81 °C (GPU Core, not the hot spot) and 92.3 W", g)
	}
	if g := gpus[1]; g.TempC != 70 || g.PowerW != -1 {
		t.Errorf("integrated GPU %+v", g)
	}
}

func TestLHMMissingServerBacksOff(t *testing.T) {
	old := lhmURL
	lhmURL = "http://127.0.0.1:1/data.json"
	defer func() { lhmURL = old }()
	var l lhmReader
	if l.read() != nil || l.retryAt.IsZero() {
		t.Fatal("a missing server must return nothing and back off")
	}
}
