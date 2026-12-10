package local

import "sync"

// The flushes of folders, shared among the writes that wait for them.
//
// Every write flushes the folder its file enters, and every staged
// upload flushes the one staging folder besides (staging.go): a
// folder's flush is what makes a new name survive a crash. A flush of a
// folder covers every name put into it before the flush began, whoever
// asked. So when several writes wait for one folder, one flush that
// begins after all their names are in serves them all; done one after
// another, as before, forty uploads at once took forty flushes of the
// staging folder in a row, and a batch of small files (the sync API,
// docs/sync-api.md section 22) was no faster than its files alone
// (docs/decisions.md, 2026-12-10).
//
// What this keeps:
//
//   - A caller returns only after a flush of its folder that began
//     after the call: the flush it returns from saw its name. Nobody
//     returns on a flush that was already under way when it asked.
//   - One flush of a folder at a time; flushes of different folders do
//     not wait for each other.
//   - Nothing is kept for a folder nobody waits for.

// dirFlushes is the flushes under way, by folder.
type dirFlushes struct {
	mu   sync.Mutex
	dirs map[string]*dirFlush
}

// dirFlush is one folder's flushes: begun counts the flushes begun,
// ended the ones that have ended; one runs at a time.
type dirFlush struct {
	cond    *sync.Cond
	begun   uint64
	ended   uint64
	running bool
	waiting int
}

func newDirFlushes() *dirFlushes { return &dirFlushes{dirs: map[string]*dirFlush{}} }

// flush returns once a run of do that began after this call has ended.
// do flushes the folder dir; it is run by one of the callers waiting,
// for all of them.
func (f *dirFlushes) flush(dir string, do func()) {
	f.mu.Lock()
	d := f.dirs[dir]
	if d == nil {
		d = &dirFlush{cond: sync.NewCond(&f.mu)}
		f.dirs[dir] = d
	}
	d.waiting++
	// The first flush that begins from now on is the one to wait for: one
	// under way began before this call and may have missed its name.
	need := d.begun + 1
	for d.ended < need {
		if d.running {
			d.cond.Wait()
			continue
		}
		d.running = true
		d.begun++
		mine := d.begun
		f.mu.Unlock()
		do()
		f.mu.Lock()
		d.running = false
		d.ended = mine
		d.cond.Broadcast()
	}
	d.waiting--
	if d.waiting == 0 {
		delete(f.dirs, dir)
	}
	f.mu.Unlock()
}
