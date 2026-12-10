package main

import (
	"fmt"
	"image/color"
	"math"
	"slices"
)

type energyLevel struct {
	Label string `json:"label"`
	Color string `json:"color"`
	lower float64
	shade color.RGBA
}

var unknownEnergy = energyLevel{Label: "数据不足", Color: "#73808b", shade: color.RGBA{115, 128, 139, 255}}

func tripEnergyScale(peak, low, high float64) []energyLevel {
	levels := []energyLevel{unknownEnergy}
	if math.IsInf(peak, 0) || math.IsNaN(peak) {
		return levels
	}
	top := 50 * max(1, math.Ceil(peak/50))
	bounds := []float64{0, top}
	for _, offset := range []float64{low, high} {
		if offset > 0 && offset < top {
			bounds = append(bounds, offset)
		}
	}
	for offset := 50.0; offset <= 500 && offset < top; offset += 50 {
		bounds = append(bounds, offset)
	}
	if top > 500 {
		step := max(100, 100*math.Ceil((top-500)/400))
		for offset := 500 + step; offset < top; offset += step {
			bounds = append(bounds, offset)
		}
	}
	slices.Sort(bounds)
	bounds = slices.Compact(bounds)
	for i, lower := range bounds[:len(bounds)-1] {
		upper := bounds[i+1]
		label := fmt.Sprintf("%g–%g", lower, upper)
		if i == 0 {
			operator := "<"
			if len(bounds) == 2 {
				operator = "≤"
			}
			label = fmt.Sprintf("%s%g", operator, upper)
		}
		shade := energyShade(lower, low, high)
		levels = append(levels, energyLevel{
			Label: label, Color: fmt.Sprintf("#%02x%02x%02x", shade.R, shade.G, shade.B),
			lower: lower, shade: shade,
		})
	}
	return levels
}

func energyShade(lower, low, high float64) color.RGBA {
	switch {
	case lower < min(50, low):
		return color.RGBA{65, 184, 138, 255}
	case lower < min(100, low):
		return color.RGBA{40, 166, 117, 255}
	case lower < low:
		return color.RGBA{18, 126, 84, 255}
	case lower < min(200, high):
		return color.RGBA{204, 146, 19, 255}
	case lower < high:
		return color.RGBA{189, 128, 14, 255}
	case lower < 250:
		return color.RGBA{232, 104, 50, 255}
	case lower < 300:
		return color.RGBA{219, 76, 52, 255}
	case lower < 350:
		return color.RGBA{195, 52, 60, 255}
	case lower < 400:
		return color.RGBA{163, 40, 61, 255}
	case lower < 450:
		return color.RGBA{133, 28, 58, 255}
	case lower < 500:
		return color.RGBA{102, 21, 52, 255}
	default:
		factor := max(0.45, math.Sqrt(500/lower))
		return color.RGBA{uint8(76 * factor), uint8(17 * factor), uint8(43 * factor), 255}
	}
}
