// Package proc starts worker processes that the OS caps and that end with
// the app: on Windows in a Job Object of their own, elsewhere with a
// watchdog inside the worker. The query workers (SPEC 2.2) and the page
// workers (3.7) use it.
//
// The owner calls Configure before the start, Limit or LimitAlone right
// after it, runs Watch in a goroutine, and calls Release once the process
// has exited. The worker calls WatchMemory first, and CheckMemory
// before it writes an answer.
package proc
