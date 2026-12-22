// Package transform changes messages on their way from one topic to another.
// Each tool is a handler for a consumer of the message broker.
//
//   - Enrich adds to a message what its sender did not know.
//   - Keep removes what its readers have no use for.
//   - Canonical is one shape for the data that many applications describe each
//     in their own way: Normalize turns any of them into it, and Deliver turns
//     it into theirs.
//   - A routing slip sends a message through the steps listed on it.
//
// Topics that take one format only are set in the broker's configuration.
//
// There is no authentication or TLS: run it only on a trusted network.
package transform
