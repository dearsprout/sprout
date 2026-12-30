package supervisor

import (
	hostexec "github.com/dearsprout/sprout/internal/adapters/exec/host"
)

const Command = hostexec.SupervisorCommand

func Run(args []string) int { return hostexec.SupervisorMain(args) }
