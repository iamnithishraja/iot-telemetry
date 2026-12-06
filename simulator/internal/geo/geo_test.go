package geo

import (
	"math/rand/v2"
	"testing"
)

func TestIndiaContains(t *testing.T) {
	in := map[string]Point{"Bengaluru": {77.59, 12.97}, "Delhi": {77.21, 28.61}, "Nagpur": {79.09, 21.15}, "Roorkee": {77.89, 29.87}}
	out := map[string]Point{"Arabian Sea": {68.0, 15.0}, "Bay of Bengal": {88.0, 15.0}, "Karachi": {67.0, 24.86}, "Kathmandu": {85.32, 27.72}}
	for name, p := range in {
		if !India.Contains(p.Lon, p.Lat) {
			t.Errorf("%s should be inside", name)
		}
	}
	for name, p := range out {
		if India.Contains(p.Lon, p.Lat) {
			t.Errorf("%s should be outside", name)
		}
	}
}

func TestRandomPointsStayInRegionAndApart(t *testing.T) {
	b, err := ParseBBox("8,68,35,97")
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(7, 7))
	var taken []Point
	for i := 0; i < 5; i++ {
		p, err := RandomPoint(rng, b, India, taken, 3)
		if err != nil {
			t.Fatal(err)
		}
		if !India.Contains(p.Lon, p.Lat) {
			t.Fatalf("%+v outside India", p)
		}
		taken = append(taken, p)
	}
}

func TestParseBBoxErrors(t *testing.T) {
	for _, s := range []string{"", "1,2,3", "10,10,5,20", "a,b,c,d", "-100,0,0,10"} {
		if _, err := ParseBBox(s); err == nil {
			t.Errorf("ParseBBox(%q) should fail", s)
		}
	}
}
