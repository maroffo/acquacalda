// ABOUTME: Tests for the tank thermal model: capacity, heating capped by the thermostat, losses, draws, shower counts
// ABOUTME: Anchored on the measured figures: 80 L tank, heater of about 1.24 kW, two 65 L showers mixed at 38 °C

package tank

import (
	"math"
	"testing"
	"time"
)

// params80 is the measured installation with a fully usable tank (eta 1), as in the sanity anchors.
func params80() Params {
	return Params{
		Liters:         80,
		HeaterW:        1240,
		CutoffC:        90,
		AmbientC:       18,
		LossWAtCutoff:  60,
		UsableFraction: 1,
		ShowerLiters:   65,
		MixC:           38,
		MinUsefulC:     40,
	}
}

func lossless() Params {
	p := params80()
	p.LossWAtCutoff = 0
	return p
}

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %.6f, want %.6f (tolerance %g)", name, got, want, tol)
	}
}

func TestDerivedQuantities(t *testing.T) {
	p := params80()
	near(t, "CapacityWhPerK", p.CapacityWhPerK(), 93.04, 1e-9)
	near(t, "LossCoeffWPerK", p.LossCoeffWPerK(), 60.0/72.0, 1e-9)
	near(t, "HeatRateKPerHour", p.HeatRateKPerHour(), 1240/93.04, 1e-9)
	// The research note says the heater warms 80 L by about 13.3 K per hour.
	near(t, "HeatRateKPerHour vs measured", p.HeatRateKPerHour(), 13.3, 0.1)
}

func TestStep(t *testing.T) {
	cap80 := params80().CapacityWhPerK()
	tests := []struct {
		name    string
		p       Params
		tankC   float64
		heaterW float64
		dt      time.Duration
		want    float64
	}{
		{"heating without losses", lossless(), 40, 1240, time.Hour, 40 + 1240/cap80},
		{"heating capped by the thermostat", lossless(), 89.9, 1240, time.Hour, 90},
		{"no heating above cutoff", lossless(), 90, 1240, time.Hour, 90},
		{"losses at cutoff match the measured watts", params80(), 90, 0, time.Hour, 90 - 60/cap80},
		{"no losses at ambient", params80(), 18, 0, time.Hour, 18},
		{"losses scale with the gap to ambient", params80(), 54, 0, time.Hour, 54 - 30/cap80},
		{"heating and losses together", params80(), 54, 1240, time.Minute, 54 + (1240-30)/60.0/cap80},
		{"zero step changes nothing", params80(), 70, 1240, 0, 70},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			near(t, "Step", tc.p.Step(tc.tankC, tc.heaterW, tc.dt), tc.want, 1e-9)
		})
	}
}

func TestHeatWh(t *testing.T) {
	cap80 := params80().CapacityWhPerK()
	tests := []struct {
		name    string
		tankC   float64
		heaterW float64
		dt      time.Duration
		want    float64
	}{
		{"full power below cutoff", 40, 1240, time.Hour, 1240},
		{"capped by the thermostat", 89.5, 1240, time.Hour, 0.5 * cap80},
		{"nothing at cutoff", 90, 1240, time.Minute, 0},
		{"nothing above cutoff", 91, 1240, time.Minute, 0},
		{"nothing with the heater off", 40, 0, time.Hour, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			near(t, "HeatWh", params80().HeatWh(tc.tankC, tc.heaterW, tc.dt), tc.want, 1e-9)
		})
	}
}

func TestDraw(t *testing.T) {
	cap80 := params80().CapacityWhPerK()
	tests := []struct {
		name     string
		tankC    float64
		energyWh float64
		inletC   float64
		want     float64
	}{
		{"ordinary draw", 60, 1000, 15, 60 - 1000/cap80},
		{"never below the inlet", 60, 100000, 15, 15},
		{"tank already below the inlet is left alone", 12, 500, 15, 12},
		{"zero draw", 60, 0, 15, 60},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			near(t, "Draw", params80().Draw(tc.tankC, tc.energyWh, tc.inletC), tc.want, 1e-9)
		})
	}
}

func TestShowerWh(t *testing.T) {
	tests := []struct {
		name   string
		inletC float64
		want   float64
	}{
		{"winter inlet", 3, 65 * 1.163 * 35},
		{"mild inlet", 15, 65 * 1.163 * 23},
		{"inlet at the mix temperature", 38, 0},
		{"inlet warmer than the mix", 40, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			near(t, "ShowerWh", params80().ShowerWh(tc.inletC), tc.want, 1e-9)
		})
	}
}

// TestTwoShowerAnchors checks the figures from the research note: two showers need about
// 3.48 kWh (tank about 52.4 °C) with the inlet at 15 °C, and about 5.29 kWh with the inlet at 3 °C.
func TestTwoShowerAnchors(t *testing.T) {
	p := params80()
	near(t, "two showers at 15 °C (Wh)", 2*p.ShowerWh(15), 3480, 5)
	near(t, "tank for two showers at 15 °C", p.TempFor(2, 15), 52.4, 0.05)
	near(t, "two showers at 3 °C (Wh)", 2*p.ShowerWh(3), 5290, 5)
}

func TestUsableWh(t *testing.T) {
	cap80 := params80().CapacityWhPerK()
	tests := []struct {
		name   string
		eta    float64
		tankC  float64
		inletC float64
		want   float64
	}{
		{"below the minimum useful temperature", 1, 39.9, 15, 0},
		{"at the minimum useful temperature", 1, 40, 15, cap80 * 25},
		{"full tank", 1, 90, 15, cap80 * 75},
		{"usable fraction applies", 0.85, 90, 15, cap80 * 75 * 0.85},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := params80()
			p.UsableFraction = tc.eta
			near(t, "UsableWh", p.UsableWh(tc.tankC, tc.inletC), tc.want, 1e-9)
		})
	}
}

func TestShowers(t *testing.T) {
	p := params80()
	near(t, "cold tank", p.Showers(39, 15), 0, 0)
	near(t, "full tank at 15 °C", p.Showers(90, 15), p.CapacityWhPerK()*75/p.ShowerWh(15), 1e-9)
	if got := p.Showers(60, 40); !math.IsInf(got, 1) {
		t.Errorf("Showers with inlet above the mix = %v, want +Inf (no heating needed)", got)
	}
}

func TestTempFor(t *testing.T) {
	tests := []struct {
		name    string
		showers float64
		inletC  float64
		want    float64
	}{
		{"no showers means no requirement", 0, 15, math.Inf(-1)},
		{"negative showers means no requirement", -1, 15, math.Inf(-1)},
		{"tiny need is floored at the minimum useful temperature", 0.1, 15, 40},
		{"two showers at 15 °C", 2, 15, 15 + 2*65*23/80.0},
		{"not capped at the cutoff", 10, 3, 3 + 10*65*35/80.0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := params80().TempFor(tc.showers, tc.inletC)
			if math.IsInf(tc.want, -1) {
				if !math.IsInf(got, -1) {
					t.Errorf("TempFor = %v, want -Inf", got)
				}
				return
			}
			near(t, "TempFor", got, tc.want, 1e-9)
		})
	}
}

func TestTempForInvertsShowers(t *testing.T) {
	for _, eta := range []float64{0.7, 0.85, 1} {
		for _, inlet := range []float64{3, 10, 15, 20} {
			for _, n := range []float64{1, 2, 2.5} {
				p := params80()
				p.UsableFraction = eta
				temp := p.TempFor(n, inlet)
				if temp <= p.MinUsefulC {
					continue
				}
				near(t, "Showers(TempFor(n))", p.Showers(temp, inlet), n, 1e-9)
			}
		}
	}
}
