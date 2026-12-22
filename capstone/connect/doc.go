// Package connect links what is outside the message broker to it, and
// applications to one another.
//
//   - Export and Import move messages out to files and in from them.
//   - Shared is a database that several applications work in.
//   - Outbox, Webhook and Call are channel adapters, for an application that
//     has a database or speaks HTTP and knows nothing of the broker.
//   - Bridge copies a topic from one broker cluster to another.
//   - Bus joins applications that each speak their own format.
//
// There is no authentication or TLS: run it only on a trusted network.
package connect
