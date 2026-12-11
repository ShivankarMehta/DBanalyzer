//go:build !windows

package analyzer

import "os/exec"

func configureOllamaProcess(*exec.Cmd) {}
