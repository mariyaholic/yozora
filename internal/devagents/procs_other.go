//go:build !windows && yozoradev

package devagents

func listRunningProcesses() []string {
	return nil
}
