package state

import "sync"

// serialQueue runs calls off the UI thread one at a time, in the order
// they were first given (P3-10 review). Calls share a key when only the
// latest counts, such as a chat's layout save or page notice: a call
// given while another with its key waits takes its place, so the queue
// never grows past one call per key and never blocks the UI thread.
type serialQueue struct {
	mu    sync.Mutex
	order []serialKey
	jobs  map[serialKey]func()
	wake  chan struct{}
	// run is held while a call runs, so take and drain wait for the call
	// on its way.
	run sync.Mutex
}

// serialKey names what a queued call is for: its kind and chat.
type serialKey struct {
	kind string
	ref  ChatRef
}

func newSerialQueue() *serialQueue {
	return &serialQueue{jobs: map[serialKey]func(){}, wake: make(chan struct{}, 1)}
}

// put queues fn under k, in place of the call waiting under k, if any.
func (q *serialQueue) put(k serialKey, fn func()) {
	q.mu.Lock()
	if _, ok := q.jobs[k]; !ok {
		q.order = append(q.order, k)
	}
	q.jobs[k] = fn
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// pop takes the first call waiting; only, when not nil, takes the call
// under that key instead.
func (q *serialQueue) pop(only *serialKey) func() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.order) == 0 {
		return nil
	}
	i := 0
	if only != nil {
		i = -1
		for j, k := range q.order {
			if k == *only {
				i = j
				break
			}
		}
		if i < 0 {
			return nil
		}
	}
	k := q.order[i]
	q.order = append(q.order[:i:i], q.order[i+1:]...)
	fn := q.jobs[k]
	delete(q.jobs, k)
	return fn
}

// runOne runs the first call waiting, and reports whether there was one.
func (q *serialQueue) runOne() bool {
	q.run.Lock()
	defer q.run.Unlock()
	fn := q.pop(nil)
	if fn != nil {
		fn()
	}
	return fn != nil
}

// take runs the call waiting under k now, on the caller's goroutine,
// after the call on its way, if any.
func (q *serialQueue) take(k serialKey) {
	q.run.Lock()
	defer q.run.Unlock()
	if fn := q.pop(&k); fn != nil {
		fn()
	}
}

// drain runs every call waiting, on the caller's goroutine.
func (q *serialQueue) drain() {
	for q.runOne() {
	}
}

// loop runs the calls as they come, until stop closes.
func (q *serialQueue) loop(stop <-chan struct{}) {
	for {
		for q.runOne() {
			select {
			case <-stop:
				return
			default:
			}
		}
		select {
		case <-q.wake:
		case <-stop:
			return
		}
	}
}
