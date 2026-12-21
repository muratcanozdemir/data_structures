// Package pregel runs graph algorithms in the manner of Pregel (Malewicz and
// others, 2010). The program is written for one vertex: in each superstep a
// vertex reads the messages sent to it in the last, changes its value and sends
// messages that arrive in the next. All vertices run a superstep before any
// starts the one after. A vertex with nothing to do votes to halt and sleeps
// until a message wakes it, and the run ends when all sleep and no message is on
// its way.
//
// The vertices are split among workers, which here are goroutines, run side by
// side within a superstep. Every few supersteps the workers' state is written
// down, and when a worker is lost they all go back to the last such checkpoint.
// The result of a run depends on the number of workers only in the order that
// messages arrive and sums are added, and not at all on how the goroutines are
// scheduled.
package pregel
