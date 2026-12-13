package geohash

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestKnownCells(t *testing.T) {
	for _, c := range []struct {
		latitude, longitude float64
		want                string
	}{
		{57.64911, 10.40744, "u4pruydqqvj"},
		{-25.382708, -49.265506, "6gkzwgjz"},
		{0, 0, "s0000"},
		{-90, -180, "00000"},
		{90, 180, "zzzzz"},
		{1, 1, ""},
	} {
		if got := Encode(c.latitude, c.longitude, len(c.want)); got != c.want {
			t.Errorf("%v, %v: %q, want %q", c.latitude, c.longitude, got, c.want)
		}
	}
}

// centre decodes a hash to the middle of its cell, and the cell's half sides.
func centre(hash string) (latitude, longitude, halfHeight, halfWidth float64) {
	lat, lon, useLon := [2]float64{-90, 90}, [2]float64{-180, 180}, true
	for _, c := range hash {
		value := strings.IndexRune(alphabet, c)
		for bit := 4; bit >= 0; bit-- {
			interval := &lat
			if useLon {
				interval = &lon
			}
			interval[1-value>>bit&1] = (interval[0] + interval[1]) / 2
			useLon = !useLon
		}
	}
	return (lat[0] + lat[1]) / 2, (lon[0] + lon[1]) / 2, (lat[1] - lat[0]) / 2, (lon[1] - lon[0]) / 2
}

func TestPointLiesInItsCell(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 1000 {
		latitude, longitude := rng.Float64()*180-90, rng.Float64()*360-180
		hash := Encode(latitude, longitude, 9)
		lat, lon, height, width := centre(hash)
		if math.Abs(lat-latitude) > height || math.Abs(lon-longitude) > width {
			t.Fatalf("%v, %v is outside %s", latitude, longitude, hash)
		}
		// A shorter hash names a larger cell round the same point.
		if short := Encode(latitude, longitude, 4); !strings.HasPrefix(hash, short) {
			t.Fatalf("%s does not start with %s", hash, short)
		}
	}
}
