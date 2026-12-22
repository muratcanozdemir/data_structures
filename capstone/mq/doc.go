// Package mq is what a program uses to talk to the message broker, so that the
// rest of it need not know how: it works with its own types, and this package
// turns them into messages and back.
//
//   - Client speaks the broker's interface, going from node to node.
//   - Mapper turns a value into a message and back.
//   - Gateway sends values, and asks questions and waits for the answers.
//   - Consumer reads a topic as a member of a group. It takes only the messages
//     it selects, hands them to several workers, and commits how far it got
//     together with what was sent in answer, in one transaction.
//   - Activate makes a handler of a plain function, which knows nothing of
//     messages.
//
// There is no authentication or TLS: run it only on a trusted network.
package mq
