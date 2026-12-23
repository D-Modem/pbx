package installer

import "net"

// net2 is the terminal side of a pipe.
type net2 struct{ net.Conn }

// pipe returns the two ends of an in-memory connection.
func pipe() (net.Conn, net.Conn) { return net.Pipe() }
