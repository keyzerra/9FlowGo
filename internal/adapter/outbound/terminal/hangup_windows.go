package terminal

import "os"

func hangup(p *os.Process, _ bool) { _ = p.Kill() }
