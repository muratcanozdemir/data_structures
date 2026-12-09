package proximity

import (
	"fmt"
	"math"
	"math/rand/v2"
)

// Positions are metres east and north of the map's south-west corner, which
// sits at this coordinate. That flat approximation is fine for a city.
const (
	originLat      = 52.0
	originLon      = 4.3
	metresPerLat   = 111_320.0
	blockMetres    = 100.0
	missingStreets = 0.12
)

func toLatLon(x, y float64) (lat, lon float64) {
	return originLat + y/metresPerLat, originLon + x/(metresPerLat*math.Cos(originLat*math.Pi/180))
}

func toXY(lat, lon float64) (x, y float64) {
	return (lon - originLon) * metresPerLat * math.Cos(originLat*math.Pi/180), (lat - originLat) * metresPerLat
}

// Vertex is a street corner.
type Vertex struct{ X, Y float64 }

// Place is a named point of interest.
type Place struct {
	Name, Kind string
	X, Y       float64
}

// City is a road network and the places on it.
type City struct {
	Vertices []Vertex
	Streets  [][2]int // pairs of vertex indexes, both directions
	Places   []Place
}

// Generate builds a made-up city on a jittered grid, with some streets missing
// and a river that only a few bridges cross. The same seed gives the same city.
func Generate(columns, rows int, seed uint64) City {
	rng := rand.New(rand.NewPCG(seed, 99))
	var city City
	for row := range rows {
		for column := range columns {
			city.Vertices = append(city.Vertices, Vertex{
				(float64(column) + 0.5 + 0.5*(rng.Float64()-0.5)) * blockMetres,
				(float64(row) + 0.5 + 0.5*(rng.Float64()-0.5)) * blockMetres,
			})
		}
	}
	river := rows / 2 // runs between rows river-1 and river
	for row := range rows {
		for column := range columns {
			at := row*columns + column
			if column+1 < columns && rng.Float64() > missingStreets {
				city.Streets = append(city.Streets, [2]int{at, at + 1})
			}
			bridge := column == columns/6 || column == 5*columns/6
			if row+1 < rows && (row+1 != river && rng.Float64() > missingStreets || row+1 == river && bridge) {
				city.Streets = append(city.Streets, [2]int{at, at + columns})
			}
		}
	}
	first := []string{"Amber", "Blue", "Cedar", "Delta", "Elm", "Fox", "Golden", "Harbor", "Iron", "Juniper"}
	kinds := []string{"Cafe", "Library", "Market", "Museum", "Pharmacy", "School", "Station", "Theatre"}
	for i := range columns * rows / 8 {
		corner := city.Vertices[rng.IntN(len(city.Vertices))]
		kind := kinds[rng.IntN(len(kinds))]
		city.Places = append(city.Places, Place{
			Name: fmt.Sprintf("%s %s %d", first[rng.IntN(len(first))], kind, i+1), Kind: kind,
			X: corner.X + 20*(rng.Float64()-0.5), Y: corner.Y + 20*(rng.Float64()-0.5),
		})
	}
	return city
}
