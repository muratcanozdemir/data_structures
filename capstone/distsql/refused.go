package distsql

import (
	"errors"
	"syscall"
)

// refused reports whether a request never reached the other node.
func refused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
