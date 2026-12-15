//go:build !linux

package tmuxcmd

import "os"

func pinSocketFallback(string, os.FileInfo) (string, func() error, error) {
	return "", nil, nil
}
