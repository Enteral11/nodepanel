//go:build !linux

package sysops

import "errors"

// ServeHelper is only supported on Linux systemd servers.
func ServeHelper(dataRoot string) error {
	return errors.New("root helper 仅支持在 Linux 服务器上以 root 运行")
}
