// Package mqops watches and steers a live topic of the message broker, without
// changing the programs that use it.
//
//   - Tap copies everything that passes to a second topic.
//   - Detour sends messages a longer way, through checks, while a switch is on.
//   - Store keeps a copy of what was on a topic, to be searched.
//   - Proxy stands between those who ask and a service, and times the answers.
//   - Prober sends test messages through a running system and checks what
//     comes back; SeparateTests keeps them out of real output.
//   - Purge empties a topic.
//
// There is no authentication or TLS: run it only on a trusted network.
package mqops
