package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/amir-saatchi/jenab/internal/id"
)

// A dry run's copy of a project (SPEC 6.8, P4-09): a folder of its own in
// the project's tmp/, with a copy of project.db and an empty objects/ for
// what the run puts in the bucket. Nothing in it reaches the project, and
// it is removed after the run.

// dryPrefix starts the names of the copies' folders in tmp/.
const dryPrefix = "dry-"

// dryRoom is the free space a dry run needs beside its copy, for what the
// run writes: its rows, downloads and bucket files.
const dryRoom = 64 << 20

// ErrNoCopySpace is a dry run without enough free disk space for its copy.
var ErrNoCopySpace = errors.New("store: not enough free disk space for a copy of the project")

// dryPragmas are the copy's writer's: it is thrown away, so nothing in it
// has to survive a power cut.
var dryPragmas = append([]string{"synchronous = OFF"}, projectPragmas...)

// DryCopy is an open copy of a project's database, with its folder.
type DryCopy struct {
	*ProjectDB
	Dir  string
	free func() // gives dryRoom back
}

// DryCopy copies the database with VACUUM INTO, on a connection of its
// own, so that neither the writer nor a reader waits for it, and opens the
// copy with query workers of its own. The bucket's index comes along, its
// files don't: no step reads them. The approvals, configs, schema version
// and marks for outside data (WithOutside) are the project's as of now.
func (p *ProjectDB) DryCopy(ctx context.Context) (_ *DryCopy, err error) {
	tmp := filepath.Join(filepath.Dir(p.path), "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	size := fileSize(p.path) + fileSize(p.path+"-wal")
	copied, free, err := takeSpace(tmp, size)
	if err != nil {
		return nil, err
	}
	defer copied()
	defer func() {
		if err != nil {
			free()
		}
	}()
	dir := filepath.Join(tmp, dryPrefix+id.New())
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	path := filepath.Join(dir, "project.db")
	if err := copyInto(ctx, p.path, path); err != nil {
		return nil, err
	}
	db, err := Open(ctx, path, Options{Format: ProjectFormat, Snapshots: filepath.Join(dir, "snapshots"), WriterPragmas: dryPragmas})
	if err != nil {
		return nil, err
	}
	return &DryCopy{ProjectDB: newProjectDB(db, dir), Dir: dir, free: free}, nil
}

// drySpace is the space that the dry runs' copies may still fill, by drive.
var drySpace = struct {
	sync.Mutex
	by map[string]int64
}{by: map[string]int64{}}

// takeSpace takes the space for a copy of size bytes in dir, with dryRoom
// beside it, or gives ErrNoCopySpace. copied gives size back once the copy
// is there and the drive's free space counts it, free the room.
func takeSpace(dir string, size int64) (copied, free func(), err error) {
	drive := strings.ToLower(filepath.VolumeName(dir))
	drySpace.Lock()
	defer drySpace.Unlock()
	if have, _, ok := freeSpace(dir); ok {
		if need := size + dryRoom + drySpace.by[drive]; int64(min(have, math.MaxInt64)) < need {
			return nil, nil, fmt.Errorf("%w: it needs %s, and the drive has %s", ErrNoCopySpace, byteText(need), byteText(int64(have)))
		}
	}
	take := func(n int64) {
		drySpace.Lock()
		defer drySpace.Unlock()
		if drySpace.by[drive] += n; drySpace.by[drive] == 0 {
			delete(drySpace.by, drive)
		}
	}
	drySpace.by[drive] += size + dryRoom
	return sync.OnceFunc(func() { take(-size) }), sync.OnceFunc(func() { take(-dryRoom) }), nil
}

// Discard closes the copy and removes its folder. A file in it that is
// still open, as a step given up on may leave, is an error on Windows:
// Discard can be called again. The room is given back in any case, as the
// run has ended and the drive's free space counts what stays.
func (c *DryCopy) Discard(ctx context.Context) error {
	defer c.free()
	err := c.Close(ctx)
	if rerr := os.RemoveAll(c.Dir); rerr != nil {
		return errors.Join(err, rerr)
	}
	return nil // a close that failed doesn't matter once the files are gone
}

// RemoveDryCopies removes the copies that dry runs left in tmp, a
// project's tmp folder: after a crash, or when a file was still open.
func RemoveDryCopies(tmp string) error {
	ents, err := os.ReadDir(tmp)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("store: %w", err)
	}
	var errs []error
	for _, e := range ents {
		if name, ok := strings.CutPrefix(e.Name(), dryPrefix); ok && id.Valid(name) {
			errs = append(errs, os.RemoveAll(filepath.Join(tmp, e.Name())))
		}
	}
	return errors.Join(errs...)
}
