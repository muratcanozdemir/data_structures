// Package geohash encodes coordinates as short strings with shared prefixes.
package geohash

const alphabet = "0123456789bcdefghjkmnpqrstuvwxyz"

// Encode returns the geohash of the cell holding the coordinate.
func Encode(latitude, longitude float64, precision int) string {
	lat, lon := [2]float64{-90, 90}, [2]float64{-180, 180}
	out := make([]byte, 0, precision)
	char, bits, useLon := 0, 0, true
	for len(out) < precision {
		value, interval := latitude, &lat
		if useLon {
			value, interval = longitude, &lon
		}
		mid := (interval[0] + interval[1]) / 2
		char <<= 1
		if value >= mid {
			char |= 1
			interval[0] = mid
		} else {
			interval[1] = mid
		}
		useLon = !useLon
		if bits++; bits == 5 {
			out = append(out, alphabet[char])
			char, bits = 0, 0
		}
	}
	return string(out)
}
