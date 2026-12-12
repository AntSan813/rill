//go:build !linux

package auth

import (
	"fmt"
	"net"
)

func ListenOperator(path string, gid int) (net.Listener, error) {
	return nil, fmt.Errorf("operator sockets require Linux SO_PEERCRED")
}
