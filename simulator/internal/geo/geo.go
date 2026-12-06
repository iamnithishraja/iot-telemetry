// Package geo picks random sensor locations inside a bounding box, optionally
// restricted to a country outline so no sensor lands in the sea.
package geo

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
)

// BBox is a latitude/longitude rectangle.
type BBox struct{ MinLat, MinLon, MaxLat, MaxLon float64 }

// ParseBBox reads "minLat,minLon,maxLat,maxLon".
func ParseBBox(s string) (BBox, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return BBox{}, fmt.Errorf("BBOX must be minLat,minLon,maxLat,maxLon, got %q", s)
	}
	var v [4]float64
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return BBox{}, fmt.Errorf("BBOX value %q: %w", p, err)
		}
		v[i] = f
	}
	b := BBox{v[0], v[1], v[2], v[3]}
	if b.MinLat >= b.MaxLat || b.MinLon >= b.MaxLon || b.MinLat < -90 || b.MaxLat > 90 || b.MinLon < -180 || b.MaxLon > 180 {
		return BBox{}, fmt.Errorf("BBOX %q is not a valid rectangle", s)
	}
	return b, nil
}

// Point is lon/lat in degrees.
type Point struct{ Lon, Lat float64 }

// Polygon is a closed ring of points.
type Polygon []Point

// Contains uses ray casting.
func (p Polygon) Contains(lon, lat float64) bool {
	in := false
	for i, j := 0, len(p)-1; i < len(p); j, i = i, i+1 {
		a, b := p[i], p[j]
		if (a.Lat > lat) != (b.Lat > lat) && lon < (b.Lon-a.Lon)*(lat-a.Lat)/(b.Lat-a.Lat)+a.Lon {
			in = !in
		}
	}
	return in
}

// India is a coarse outline of mainland India (about 60 km accuracy). Good enough
// to keep simulated sensors on land; not for anything that needs real borders.
var India = Polygon{
	{68.8, 23.0}, {70.3, 20.9}, {72.6, 21.2}, {72.8, 19.0}, {73.7, 15.5}, {74.8, 12.9},
	{76.3, 9.9}, {77.5, 8.1}, {78.2, 8.9}, {79.8, 10.3}, {80.3, 13.1}, {80.2, 15.5},
	{82.3, 16.6}, {84.9, 19.3}, {86.9, 20.8}, {88.1, 21.6}, {88.7, 22.5}, {88.6, 24.3},
	{88.2, 26.4}, {84.1, 27.4}, {80.1, 28.8}, {80.3, 30.2}, {78.8, 31.3}, {77.8, 32.6},
	{78.4, 34.2}, {77.0, 35.4}, {74.6, 34.5}, {74.6, 32.6}, {74.6, 31.1}, {73.4, 29.9},
	{71.5, 27.9}, {70.1, 27.2}, {69.6, 26.6}, {70.6, 25.7}, {71.1, 24.6}, {68.7, 23.9},
}

// Regions maps REGION names to outlines.
var Regions = map[string]Polygon{"india": India}

// RandomPoint returns a point inside b (and inside poly when it is non-nil).
// minSepDeg keeps sensors apart so their map bubbles do not overlap.
func RandomPoint(rng *rand.Rand, b BBox, poly Polygon, taken []Point, minSepDeg float64) (Point, error) {
	for attempt := 0; attempt < 10_000; attempt++ {
		p := Point{
			Lat: b.MinLat + rng.Float64()*(b.MaxLat-b.MinLat),
			Lon: b.MinLon + rng.Float64()*(b.MaxLon-b.MinLon),
		}
		if poly != nil && !poly.Contains(p.Lon, p.Lat) {
			continue
		}
		ok := true
		sep := minSepDeg
		if attempt > 5_000 {
			sep /= 4 // crowded box: relax the spacing rather than fail
		}
		for _, t := range taken {
			if (t.Lat-p.Lat)*(t.Lat-p.Lat)+(t.Lon-p.Lon)*(t.Lon-p.Lon) < sep*sep {
				ok = false
				break
			}
		}
		if ok {
			p.Lat, p.Lon = round4(p.Lat), round4(p.Lon)
			return p, nil
		}
	}
	return Point{}, fmt.Errorf("could not place a sensor inside %+v; is the bounding box outside the region?", b)
}

func round4(f float64) float64 { return float64(int64(f*10000+0.5*sign(f))) / 10000 }

func sign(f float64) float64 {
	if f < 0 {
		return -1
	}
	return 1
}
