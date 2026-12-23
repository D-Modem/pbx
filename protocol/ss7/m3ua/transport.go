package m3ua

import "github.com/D-Modem/pbx/protocol/ss7/sctp"

// PPID is the SCTP payload protocol identifier of M3UA.
const PPID = 3

// Port is the SCTP port of M3UA.
const Port = 2905

// ErrClosed tells that the association is closed.
var ErrClosed = sctp.ErrClosed
