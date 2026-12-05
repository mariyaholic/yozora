//go:build !windows && yozoradev

package detect

// RunningProcesses is only implemented on Windows, where Yozora runs.
func RunningProcesses([]App) ([]Process, error) { return nil, nil }
