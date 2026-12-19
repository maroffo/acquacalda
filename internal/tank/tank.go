// ABOUTME: Thermal model of the water heater: the state is the mean tank temperature in °C, all functions are pure
// ABOUTME: Heating capped by the rod thermostat, losses toward ambient, draws, and the shower count a temperature holds

// Package tank models an electric water heater as a single well-mixed mass of water.
//
// The only state is the mean tank temperature. The thermostat cutoff is the one moment
// when that temperature is known for certain (tank full); everything else is an estimate.
package tank

import (
	"math"
	"time"
)

// waterWhPerLiterK is the heat capacity of one liter of water, in Wh per kelvin.
const waterWhPerLiterK = 1.163

// Params describes the installation and the shower the service plans for.
type Params struct {
	Liters         float64 // tank volume
	HeaterW        float64 // nominal heater power
	CutoffC        float64 // temperature at which the rod thermostat cuts the heater
	AmbientC       float64 // air temperature around the tank
	LossWAtCutoff  float64 // standing losses measured with the tank at CutoffC
	UsableFraction float64 // share of the stored heat a shower can actually use (stratification, mixing)
	ShowerLiters   float64 // liters of mixed water per shower
	MixC           float64 // temperature of the mixed shower water
	MinUsefulC     float64 // below this mean temperature the tank gives no usable shower
}

// CapacityWhPerK is the heat capacity of the full tank.
func (p Params) CapacityWhPerK() float64 {
	return p.Liters * waterWhPerLiterK
}

// LossCoeffWPerK is the loss coefficient derived from the losses measured at cutoff.
func (p Params) LossCoeffWPerK() float64 {
	return p.LossWAtCutoff / (p.CutoffC - p.AmbientC)
}

// HeatRateKPerHour is how fast the heater raises the mean tank temperature, ignoring losses.
func (p Params) HeatRateKPerHour() float64 {
	return p.HeaterW / p.CapacityWhPerK()
}

// HeatWh is the energy the heater puts into the water over dt starting from tankC:
// heaterW for the whole step, but never more than what brings the tank to CutoffC.
// Above the cutoff the thermostat keeps the heater off and the result is zero.
func (p Params) HeatWh(tankC, heaterW float64, dt time.Duration) float64 {
	if heaterW <= 0 || tankC >= p.CutoffC {
		return 0
	}
	return min(heaterW*dt.Hours(), (p.CutoffC-tankC)*p.CapacityWhPerK())
}

// Step advances the tank by dt with the heater drawing heaterW: heat (capped at CutoffC by the
// thermostat), then losses toward AmbientC computed on the starting temperature.
func (p Params) Step(tankC, heaterW float64, dt time.Duration) float64 {
	c := p.CapacityWhPerK()
	heated := tankC + p.HeatWh(tankC, heaterW, dt)/c
	return heated - p.LossCoeffWPerK()*(tankC-p.AmbientC)*dt.Hours()/c
}

// Draw removes energyWh of heat from the tank, as hot water replaced by inlet water.
// The tank never drops below inletC; a tank already colder than the inlet is left as it is.
func (p Params) Draw(tankC, energyWh, inletC float64) float64 {
	if tankC <= inletC {
		return tankC
	}
	return max(inletC, tankC-energyWh/p.CapacityWhPerK())
}

// ShowerWh is the heat one shower takes from the tank with water entering at inletC.
func (p Params) ShowerWh(inletC float64) float64 {
	return max(0, p.ShowerLiters*waterWhPerLiterK*(p.MixC-inletC))
}

// UsableWh is the heat a shower can use from a tank at tankC: zero below MinUsefulC.
func (p Params) UsableWh(tankC, inletC float64) float64 {
	if tankC < p.MinUsefulC {
		return 0
	}
	return max(0, p.CapacityWhPerK()*(tankC-inletC)*p.UsableFraction)
}

// Showers is how many showers a tank at tankC can give. It is +Inf when the inlet is already
// at or above the mix temperature, because then a shower needs no heat from the tank.
func (p Params) Showers(tankC, inletC float64) float64 {
	need := p.ShowerWh(inletC)
	if need <= 0 {
		return math.Inf(1)
	}
	return p.UsableWh(tankC, inletC) / need
}

// TempFor is the mean tank temperature that holds the given number of showers, the inverse of
// Showers. It returns -Inf for showers <= 0 (no requirement) and is never below MinUsefulC
// otherwise. It is not capped at CutoffC: callers decide what to do with an unreachable target.
func (p Params) TempFor(showers, inletC float64) float64 {
	if showers <= 0 {
		return math.Inf(-1)
	}
	rise := showers * p.ShowerWh(inletC) / (p.CapacityWhPerK() * p.UsableFraction)
	return max(p.MinUsefulC, inletC+rise)
}
