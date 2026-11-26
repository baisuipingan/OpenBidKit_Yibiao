//go:build !linux && !darwin

package wordconvert

import "os/exec"

func cancelProcessTree(_ *exec.Cmd) {}
