//go:build !unix

package tmuxcmd

func isPlatformSocketPinUnsupported(error) bool {
	return false
}
