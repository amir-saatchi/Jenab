package sqlworker

import "github.com/amir-saatchi/jenab/internal/proc"

// limits is a worker's hold on its process (internal/proc).
type limits struct{ *proc.Job }

// kill ends the worker.
func (l limits) kill() { l.Kill() }

// peak is the most memory the worker has used, for tests.
func (l limits) peak() uint64 { return l.Peak() }
