package job

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"faster-whisper-gui/internal/transcribe"
)

// fakeEngine lets tests control transcription timing/outcome without a real
// whisper-cli process, and records how many calls were in flight at once so
// tests can assert the queue never runs two jobs concurrently.
type fakeEngine struct {
	mu         sync.Mutex
	running    int
	maxRunning int
	delay      time.Duration
	err        error

	// noSRT makes a successful run write no subtitle, like whisper-cli exiting 0
	// after failing to open its output file.
	noSRT bool
	// asciiOnly mimics whisper-cli on a GBK system: an output prefix with a
	// character outside the system ANSI code page cannot be opened, so nothing is
	// written (and the exit status is still 0).
	asciiOnly bool
	prefixes  []string // OutputPrefix of every call
}

const fakeSRT = "1\n00:00:00,000 --> 00:00:02,000\nHello\n\n"

func isASCII(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

func (f *fakeEngine) Transcribe(ctx context.Context, opts transcribe.Options, onProgress func(transcribe.Progress)) error {
	f.mu.Lock()
	f.running++
	if f.running > f.maxRunning {
		f.maxRunning = f.running
	}
	f.prefixes = append(f.prefixes, opts.OutputPrefix)
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.running--
		f.mu.Unlock()
	}()

	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if onProgress != nil {
		onProgress(transcribe.Progress{Percent: 100})
	}
	if f.err != nil {
		return f.err
	}
	// Only the file-name part matters: the directory (e.g. a temp dir under a
	// non-ASCII user name) is something real whisper-cli handles as long as the
	// characters exist in the ANSI code page.
	if f.noSRT || (f.asciiOnly && !isASCII(filepath.Base(opts.OutputPrefix))) {
		return nil
	}
	return os.WriteFile(opts.OutputPrefix+".srt", []byte(fakeSRT), 0o644)
}

// fakePublisher records every published event for assertions.
type fakePublisher struct {
	mu     sync.Mutex
	events []publishedEvent
}

type publishedEvent struct {
	jobID string
	typ   string
	data  any
}

func (p *fakePublisher) Publish(jobID string, eventType string, data any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, publishedEvent{jobID, eventType, data})
}

func (p *fakePublisher) eventTypesFor(jobID string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, e := range p.events {
		if e.jobID == jobID {
			out = append(out, e.typ)
		}
	}
	return out
}

func noopFfmpeg(ctx context.Context, mediaPath, outWavPath string) error { return nil }

func fixedDuration(d time.Duration) func(context.Context, string) (time.Duration, error) {
	return func(ctx context.Context, mediaPath string) (time.Duration, error) { return d, nil }
}

func waitForStatus(t *testing.T, store *Store, id string, want Status, timeout time.Duration) Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if j, ok := store.Get(id); ok && j.Status == want {
			return j
		}
		if time.Now().After(deadline) {
			j, _ := store.Get(id)
			t.Fatalf("job %s did not reach status %s within %s (last status: %s)", id, want, timeout, j.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitForEventCount polls until at least n events of type typ were published
// for the job: the queue marks a job terminal in the store a moment before it
// publishes the matching event, so a read right after waitForStatus races it.
func waitForEventCount(t *testing.T, pub *fakePublisher, id, typ string, n int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for countEvents(pub, id, typ) < n {
		if time.Now().After(deadline) {
			t.Fatalf("job %s: %d %q events within %s, want %d (events: %v)", id, countEvents(pub, id, typ), typ, timeout, n, pub.eventTypesFor(id))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestQueueRunsJobsSequentially(t *testing.T) {
	store := NewStore()
	pub := &fakePublisher{}
	engine := &fakeEngine{delay: 100 * time.Millisecond}
	pipeline := Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        engine,
	}
	q := NewQueue(store, pipeline, pub)

	mediaDir := t.TempDir() // a job that finishes really writes its .srt next to the media
	j1, err := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "1.mp4"), OutputMode: OutputSameAsSource})
	if err != nil {
		t.Fatalf("Submit(1): %v", err)
	}
	j2, err := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "2.mp4"), OutputMode: OutputSameAsSource})
	if err != nil {
		t.Fatalf("Submit(2): %v", err)
	}

	waitForStatus(t, store, j2.ID, StatusDone, 2*time.Second)
	j1Final := waitForStatus(t, store, j1.ID, StatusDone, 2*time.Second)
	if j1Final.SRTPath == "" {
		t.Error("expected SRTPath to be set on a done job")
	}

	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.maxRunning > 1 {
		t.Fatalf("maxRunning = %d, want at most 1 (jobs must run one at a time)", engine.maxRunning)
	}
}

func TestQueueCancel(t *testing.T) {
	store := NewStore()
	pub := &fakePublisher{}
	engine := &fakeEngine{delay: 5 * time.Second}
	pipeline := Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        engine,
	}
	q := NewQueue(store, pipeline, pub)

	j, err := q.Submit(Request{MediaPath: `E:\v\1.mp4`, OutputMode: OutputSameAsSource})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	waitForStatus(t, store, j.ID, StatusTranscribing, 2*time.Second)

	if !store.Cancel(j.ID) {
		t.Fatal("Cancel returned false")
	}

	waitForStatus(t, store, j.ID, StatusCanceled, 2*time.Second)

	waitForEventCount(t, pub, j.ID, "canceled", 1, 2*time.Second)
}

func TestQueueEngineFailure(t *testing.T) {
	store := NewStore()
	pub := &fakePublisher{}
	engine := &fakeEngine{err: errors.New("boom")}
	pipeline := Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        engine,
	}
	q := NewQueue(store, pipeline, pub)

	j, err := q.Submit(Request{MediaPath: `E:\v\1.mp4`, OutputMode: OutputSameAsSource})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	final := waitForStatus(t, store, j.ID, StatusFailed, 2*time.Second)
	if final.Error == "" {
		t.Error("expected Error to be set on a failed job")
	}

	waitForEventCount(t, pub, j.ID, "error", 1, 2*time.Second)
}

func TestQueueCancelWhileQueued(t *testing.T) {
	store := NewStore()
	pub := &fakePublisher{}
	engine := &fakeEngine{delay: 5 * time.Second}
	pipeline := Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        engine,
	}
	q := NewQueue(store, pipeline, pub)

	running, _ := q.Submit(Request{MediaPath: `E:\v\1.mp4`, OutputMode: OutputSameAsSource})
	waiting, _ := q.Submit(Request{MediaPath: `E:\v\2.mp4`, OutputMode: OutputSameAsSource})
	waitForStatus(t, store, running.ID, StatusTranscribing, 2*time.Second)

	if !q.Cancel(waiting.ID) {
		t.Fatal("Cancel on a queued job returned false")
	}
	waitForStatus(t, store, waiting.ID, StatusCanceled, time.Second)

	// Let the first job finish; the canceled one must never start.
	q.Cancel(running.ID)
	waitForStatus(t, store, running.ID, StatusCanceled, 2*time.Second)
	time.Sleep(50 * time.Millisecond)
	if j, _ := store.Get(waiting.ID); j.Status != StatusCanceled {
		t.Fatalf("queued-canceled job ended as %s, want canceled", j.Status)
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.maxRunning != 1 {
		t.Fatalf("maxRunning = %d, want 1 (canceled job must not run)", engine.maxRunning)
	}
}

type panicEngine struct{}

func (panicEngine) Transcribe(context.Context, transcribe.Options, func(transcribe.Progress)) error {
	panic("kaboom")
}

func TestQueueSurvivesWorkerPanic(t *testing.T) {
	store := NewStore()
	pub := &fakePublisher{}
	pipeline := Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        panicEngine{},
	}
	q := NewQueue(store, pipeline, pub)

	j1, _ := q.Submit(Request{MediaPath: `E:\v\1.mp4`, OutputMode: OutputSameAsSource})
	waitForStatus(t, store, j1.ID, StatusFailed, 2*time.Second)

	// The worker goroutine must still be alive for the next job.
	j2, _ := q.Submit(Request{MediaPath: `E:\v\2.mp4`, OutputMode: OutputSameAsSource})
	waitForStatus(t, store, j2.ID, StatusFailed, 2*time.Second)
}

func TestQueueProbeFailureIsNotFatal(t *testing.T) {
	store := NewStore()
	pub := &fakePublisher{}
	pipeline := Pipeline{
		ExtractAudio: noopFfmpeg,
		ProbeDuration: func(context.Context, string) (time.Duration, error) {
			return 0, errors.New("N/A")
		},
		TmpDir: t.TempDir(),
		Engine: &fakeEngine{},
	}
	q := NewQueue(store, pipeline, pub)

	j, _ := q.Submit(Request{MediaPath: filepath.Join(t.TempDir(), "1.mp4"), OutputMode: OutputSameAsSource})
	waitForStatus(t, store, j.ID, StatusDone, 2*time.Second)
}

func TestQueueFullReturnsErrQueueFull(t *testing.T) {
	store := NewStore()
	block := make(chan struct{})
	pipeline := Pipeline{
		ExtractAudio: func(ctx context.Context, _, _ string) error {
			select {
			case <-block:
			case <-ctx.Done():
			}
			return nil
		},
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        &fakeEngine{},
	}
	q := NewQueue(store, pipeline, &fakePublisher{})
	defer close(block)
	// Once unblocked the worker really processes jobs (writing files); drain it
	// before the temp directories are removed.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = q.Shutdown(ctx)
	})
	mediaDir := t.TempDir()

	var fullErr error
	for i := 0; i < 200 && fullErr == nil; i++ {
		_, fullErr = q.Submit(Request{MediaPath: filepath.Join(mediaDir, fmt.Sprintf("%d.mp4", i)), OutputMode: OutputSameAsSource})
	}
	if !errors.Is(fullErr, ErrQueueFull) {
		t.Fatalf("Submit never reported ErrQueueFull, last err = %v", fullErr)
	}
	// The rejected job must not linger in the store as a phantom "queued" job.
	for _, j := range store.List() {
		if j.Status == StatusQueued && j.ctx.Err() != nil {
			t.Fatal("rejected job left in store")
		}
	}
}

// PostProcess works on the scratch subtitle in TmpDir, so the destination only
// ever sees the cleaned file; a PostProcess failure still delivers the raw one.
func TestQueuePostProcessRunsBeforeDoneAndNeverFailsTheJob(t *testing.T) {
	const cleaned = "cleaned by PostProcess\n"
	for _, tc := range []struct {
		name string
		err  error
		want string // what must end up next to the media
	}{
		{"cleaned copy is delivered", nil, fakeSRT + cleaned},
		{"error is non-fatal, raw output is delivered", errors.New("disk full"), fakeSRT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewStore()
			mediaDir, tmpDir := t.TempDir(), t.TempDir()
			var gotPath string
			var statusAtCall Status
			var existedAtCall bool
			pipeline := Pipeline{
				ExtractAudio:  noopFfmpeg,
				ProbeDuration: fixedDuration(time.Second),
				TmpDir:        tmpDir,
				Engine:        &fakeEngine{},
			}
			var jobID string
			pipeline.PostProcess = func(srtPath string) error {
				gotPath = srtPath
				_, statErr := os.Stat(srtPath)
				existedAtCall = statErr == nil
				j, _ := store.Get(jobID)
				statusAtCall = j.Status
				if tc.err == nil { // what the real cleanup does: rewrite the file it is given
					f, err := os.OpenFile(srtPath, os.O_APPEND|os.O_WRONLY, 0)
					if err != nil {
						return err
					}
					if _, err := f.WriteString(cleaned); err != nil {
						f.Close()
						return err
					}
					return f.Close()
				}
				return tc.err
			}
			q := NewQueue(store, pipeline, &fakePublisher{})
			j, _ := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "clip.mp4"), OutputMode: OutputSameAsSource})
			jobID = j.ID

			final := waitForStatus(t, store, j.ID, StatusDone, 2*time.Second)
			if want := filepath.Join(mediaDir, "clip.srt"); final.SRTPath != want {
				t.Errorf("SRTPath = %q, want %q", final.SRTPath, want)
			}
			if gotPath != filepath.Join(tmpDir, j.ID+".srt") {
				t.Errorf("PostProcess path = %q, want the scratch subtitle in TmpDir", gotPath)
			}
			if !existedAtCall {
				t.Error("the subtitle must already exist when PostProcess runs")
			}
			if statusAtCall.IsTerminal() {
				t.Errorf("PostProcess must run before the job is marked done, status was %s", statusAtCall)
			}
			if got, err := os.ReadFile(final.SRTPath); err != nil || string(got) != tc.want {
				t.Errorf("delivered subtitle = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// The reported bug: whisper-cli on a GBK system cannot open an output path with a
// character outside the ANSI code page (here the katakana middle dot) and still
// exits 0, so the job claimed "saved" while no .srt existed. The engine must be
// given an ASCII scratch path, and the queue must move the result to the real,
// Unicode destination itself.
func TestQueueDeliversSubtitleWithNonANSIFileName(t *testing.T) {
	store := NewStore()
	mediaDir, tmpDir := t.TempDir(), t.TempDir()
	media := filepath.Join(mediaDir, "YouTuber・経営者・元政治家…今年、100人 [yB9sWbzWrhk].mkv")
	want := strings.TrimSuffix(media, ".mkv") + ".srt"
	// An old subtitle from an earlier run is replaced, as whisper-cli itself would.
	if err := os.WriteFile(want, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	engine := &fakeEngine{asciiOnly: true}
	q := NewQueue(store, Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        tmpDir,
		Engine:        engine,
	}, &fakePublisher{})

	j, err := q.Submit(Request{MediaPath: media, OutputMode: OutputSameAsSource})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	final := waitForStatus(t, store, j.ID, StatusDone, 2*time.Second)

	if final.SRTPath != want {
		t.Errorf("SRTPath = %q, want %q", final.SRTPath, want)
	}
	if got, err := os.ReadFile(want); err != nil || string(got) != fakeSRT {
		t.Errorf("subtitle at the destination = %q, %v; want the new transcription", got, err)
	}
	engine.mu.Lock()
	prefix := engine.prefixes[0]
	engine.mu.Unlock()
	if filepath.Dir(prefix) != tmpDir || !isASCII(filepath.Base(prefix)) {
		t.Errorf("engine OutputPrefix = %q, want an ASCII name inside TmpDir", prefix)
	}
	assertDirEntries(t, tmpDir) // scratch WAV/SRT are cleaned up
}

// assertDirEntries checks that dir holds exactly the named files. The queue marks
// a job terminal before its deferred cleanup (removing the scratch WAV/SRT) has
// run, so a single read right after waitForStatus races it; poll briefly.
func assertDirEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	var got []string
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		got = got[:0]
		for _, e := range entries {
			got = append(got, e.Name())
		}
		if strings.Join(got, "\n") == strings.Join(want, "\n") {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("entries in %s = %q, want %q", dir, got, want)
			return
		}
	}
}

// A clean exit that left no subtitle behind must fail the job, never "done".
func TestQueueFailsWhenEngineWritesNoSubtitle(t *testing.T) {
	store := NewStore()
	pub := &fakePublisher{}
	mediaDir, tmpDir := t.TempDir(), t.TempDir()
	q := NewQueue(store, Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        tmpDir,
		Engine:        &fakeEngine{noSRT: true},
	}, pub)

	j, _ := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "clip.mp4"), OutputMode: OutputSameAsSource})
	final := waitForStatus(t, store, j.ID, StatusFailed, 2*time.Second)

	if !strings.Contains(final.Error, "no subtitle") {
		t.Errorf("Error = %q, want it to say no subtitle was produced", final.Error)
	}
	if final.SRTPath != "" {
		t.Errorf("SRTPath = %q on a failed job, want empty", final.SRTPath)
	}
	if _, err := os.Stat(filepath.Join(mediaDir, "clip.srt")); err == nil {
		t.Error("no .srt should exist at the destination")
	}
	if got := pub.eventTypesFor(j.ID); got[len(got)-1] != "error" {
		t.Errorf("last event = %v, want an error event", got)
	}
	assertDirEntries(t, tmpDir)
}

// When the finished subtitle cannot be placed at all (here a directory squats on
// the target, so neither the atomic replace nor a write in place can work) the job
// fails with the reason — and the transcript, which cost minutes of GPU time, is
// kept rather than deleted with the scratch files.
func TestQueueFailsWhenSubtitleCannotBeDeliverButKeepsTheTranscript(t *testing.T) {
	store := NewStore()
	mediaDir, tmpDir := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(mediaDir, "clip.srt"), 0o755); err != nil {
		t.Fatal(err)
	}
	q := NewQueue(store, Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        tmpDir,
		Engine:        &fakeEngine{},
	}, &fakePublisher{})

	j, _ := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "clip.mp4"), OutputMode: OutputSameAsSource})
	final := waitForStatus(t, store, j.ID, StatusFailed, 2*time.Second)

	kept := filepath.Join(tmpDir, j.ID+".kept.srt")
	if !strings.Contains(final.Error, "save subtitle") || !strings.Contains(final.Error, "clip.srt") {
		t.Errorf("Error = %q, want it to name the subtitle that could not be saved", final.Error)
	}
	if !strings.Contains(final.Error, kept) {
		t.Errorf("Error = %q, want it to say where the transcript was kept (%s)", final.Error, kept)
	}
	assertDirEntries(t, tmpDir, j.ID+".kept.srt") // scratch WAV gone, transcript kept
	if got, err := os.ReadFile(kept); err != nil || string(got) != fakeSRT {
		t.Errorf("kept transcript = %q, %v; want the engine's output", got, err)
	}
}

// An existing .srt that another program holds open (a player, an editor) passes
// the submit-time writability probe and used to be overwritten in place by
// whisper-cli, but cannot be replaced by a rename on Windows. The job must still
// deliver, by writing into the existing file.
func TestQueueDeliversOverAnExistingSubtitleHeldOpenElsewhere(t *testing.T) {
	store := NewStore()
	mediaDir, tmpDir := t.TempDir(), t.TempDir()
	dst := filepath.Join(mediaDir, "clip.srt")
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(dst) // read handle without delete-sharing, like most programs' open
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	q := NewQueue(store, Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        tmpDir,
		Engine:        &fakeEngine{},
	}, &fakePublisher{})

	j, _ := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "clip.mp4"), OutputMode: OutputSameAsSource})
	final := waitForStatus(t, store, j.ID, StatusDone, 2*time.Second)

	if final.SRTPath != dst {
		t.Errorf("SRTPath = %q, want %q", final.SRTPath, dst)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != fakeSRT {
		t.Errorf("subtitle = %q, %v; want the new transcription", got, err)
	}
	assertDirEntries(t, mediaDir, "clip.srt") // no stray .atomic-*.tmp
	assertDirEntries(t, tmpDir)
}

func TestQueuePostProcessSkippedWhenTranscriptionFails(t *testing.T) {
	store := NewStore()
	called := false
	q := NewQueue(store, Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        &fakeEngine{err: errors.New("boom")},
		PostProcess:   func(string) error { called = true; return nil },
	}, &fakePublisher{})
	j, _ := q.Submit(Request{MediaPath: `E:\v\clip.mp4`, OutputMode: OutputSameAsSource})
	waitForStatus(t, store, j.ID, StatusFailed, 2*time.Second)
	if called {
		t.Fatal("PostProcess must not run for a failed job")
	}
}

func TestSubmitRejectsDuplicateTargetAtomically(t *testing.T) {
	pipeline := Pipeline{
		ExtractAudio:  noopFfmpeg,
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        &fakeEngine{delay: 500 * time.Millisecond},
	}
	q := NewQueue(NewStore(), pipeline, &fakePublisher{})
	// The one accepted job really writes its .srt (into a temp dir); stop it
	// before the temp directories are removed.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = q.Shutdown(ctx)
	})
	req := Request{MediaPath: filepath.Join(t.TempDir(), "media.mp4"), OutputMode: OutputSameAsSource}

	const n = 20
	var wg sync.WaitGroup
	var ok, dup int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, err := q.Submit(req); {
			case err == nil:
				atomic.AddInt32(&ok, 1)
			case errors.Is(err, ErrDuplicateTarget):
				atomic.AddInt32(&dup, 1)
			}
		}()
	}
	wg.Wait()
	if ok != 1 || dup != n-1 {
		t.Fatalf("accepted=%d duplicates=%d, want 1 and %d", ok, dup, n-1)
	}
}

func TestShutdownCancelsJobsAndRefusesNewOnes(t *testing.T) {
	store := NewStore()
	block := make(chan struct{})
	pipeline := Pipeline{
		ExtractAudio: func(ctx context.Context, _, _ string) error {
			select {
			case <-block:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		},
		ProbeDuration: fixedDuration(time.Second),
		TmpDir:        t.TempDir(),
		Engine:        &fakeEngine{},
	}
	q := NewQueue(store, pipeline, &fakePublisher{})
	defer close(block)

	running, _ := q.Submit(Request{MediaPath: `E:\v\1.mp4`, OutputMode: OutputSameAsSource})
	waiting, _ := q.Submit(Request{MediaPath: `E:\v\2.mp4`, OutputMode: OutputSameAsSource})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := q.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	for _, id := range []string{running.ID, waiting.ID} {
		if j, _ := store.Get(id); j.Status != StatusCanceled {
			t.Errorf("job %s status = %s, want canceled", id, j.Status)
		}
	}
	if _, err := q.Submit(Request{MediaPath: `E:\v\3.mp4`, OutputMode: OutputSameAsSource}); !errors.Is(err, ErrQueueClosed) {
		t.Fatalf("Submit after Shutdown = %v, want ErrQueueClosed", err)
	}
	if err := q.Shutdown(ctx); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
}

// proofreadFixture wires a queue with fake proofreading funcs.
func newProofreadQueue(t *testing.T, engine *fakeEngine, p Pipeline) (*Queue, *Store, *fakePublisher) {
	t.Helper()
	store := NewStore()
	pub := &fakePublisher{}
	p.ExtractAudio = noopFfmpeg
	p.ProbeDuration = fixedDuration(time.Second)
	p.TmpDir = t.TempDir()
	p.Engine = engine
	q := NewQueue(store, p, pub)
	// Registered after t.TempDir, so it runs first: no worker is still using
	// the directories when they are removed.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = q.Shutdown(ctx)
	})
	return q, store, pub
}

func stagesFor(pub *fakePublisher, id string) []string {
	pub.mu.Lock()
	defer pub.mu.Unlock()
	var out []string
	for _, e := range pub.events {
		if e.jobID != id || e.typ != "progress" {
			continue
		}
		if m, ok := e.data.(map[string]any); ok {
			out = append(out, m["stage"].(string))
		}
	}
	return out
}

func countEvents(pub *fakePublisher, id, typ string) int {
	n := 0
	for _, ty := range pub.eventTypesFor(id) {
		if ty == typ {
			n++
		}
	}
	return n
}

const proofreadSRT = "1\n00:00:00,000 --> 00:00:02,000\nFixed\n\n"

func TestProofreadStageRunsAfterTranscriptionAndDeliversProofread(t *testing.T) {
	var got []byte
	q, store, pub := newProofreadQueue(t, &fakeEngine{}, Pipeline{
		ProofreadBytes: func(ctx context.Context, src []byte, onProgress func(done, total int)) ([]byte, string, error) {
			got = src
			onProgress(1, 2)
			onProgress(2, 2)
			return []byte(proofreadSRT), "3 cues, 1 changed", nil
		},
	})
	mediaDir := t.TempDir()
	j, err := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "a.mp4"), OutputMode: OutputSameAsSource, Proofread: true})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForStatus(t, store, j.ID, StatusDone, 2*time.Second)
	if string(got) != fakeSRT {
		t.Errorf("ProofreadBytes got %q, want the cleaned subtitle", got)
	}
	data, err := os.ReadFile(filepath.Join(mediaDir, "a.srt"))
	if err != nil || string(data) != proofreadSRT {
		t.Errorf("delivered = %q, %v; want the proofread subtitle", data, err)
	}
	if done.SRTPath != filepath.Join(mediaDir, "a.srt") {
		t.Errorf("SRTPath = %q", done.SRTPath)
	}
	stages := strings.Join(stagesFor(pub, j.ID), ",")
	ti, pi := strings.Index(stages, "transcribing"), strings.Index(stages, "proofreading")
	if ti < 0 || pi < ti {
		t.Errorf("stages = %s; want transcribing then proofreading", stages)
	}
	waitForEventCount(t, pub, j.ID, "done", 1, 2*time.Second)
	time.Sleep(20 * time.Millisecond) // then confirm it is not published twice
	if n := countEvents(pub, j.ID, "done"); n != 1 {
		t.Errorf("done events = %d, want 1", n)
	}
	assertDirEntries(t, mediaDir, "a.srt")
}

func TestProofreadFailureDeliversCleanedSubtitleWithWarning(t *testing.T) {
	q, store, pub := newProofreadQueue(t, &fakeEngine{}, Pipeline{
		ProofreadBytes: func(context.Context, []byte, func(int, int)) ([]byte, string, error) {
			return nil, "", errors.New("ollama unreachable")
		},
	})
	mediaDir := t.TempDir()
	j, _ := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "a.mp4"), OutputMode: OutputSameAsSource, Proofread: true})
	done := waitForStatus(t, store, j.ID, StatusDone, 2*time.Second)
	if !strings.Contains(done.Message, "proofreading skipped") {
		t.Errorf("Message = %q, want it to contain %q", done.Message, "proofreading skipped")
	}
	if done.Error != "" {
		t.Errorf("Error = %q, want empty (job is not failed)", done.Error)
	}
	data, err := os.ReadFile(filepath.Join(mediaDir, "a.srt"))
	if err != nil || string(data) != fakeSRT {
		t.Errorf("delivered = %q, %v; want the cleaned subtitle unchanged", data, err)
	}
	waitForEventCount(t, pub, j.ID, "done", 1, 2*time.Second)
	time.Sleep(20 * time.Millisecond) // then confirm it is not published twice
	if n := countEvents(pub, j.ID, "done"); n != 1 {
		t.Errorf("done events = %d, want 1", n)
	}
}

func TestCancelDuringTranscriptionDeliversNothing(t *testing.T) {
	called := false
	q, store, pub := newProofreadQueue(t, &fakeEngine{delay: 5 * time.Second}, Pipeline{
		ProofreadBytes: func(context.Context, []byte, func(int, int)) ([]byte, string, error) {
			called = true
			return nil, "", nil
		},
	})
	mediaDir := t.TempDir()
	j, _ := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "a.mp4"), OutputMode: OutputSameAsSource, Proofread: true})
	waitForStatus(t, store, j.ID, StatusTranscribing, 2*time.Second)
	q.Cancel(j.ID)
	waitForStatus(t, store, j.ID, StatusCanceled, 2*time.Second)
	if called {
		t.Error("ProofreadBytes was called for a job canceled during transcription")
	}
	assertDirEntries(t, mediaDir)
	waitForEventCount(t, pub, j.ID, "canceled", 1, 2*time.Second)
	time.Sleep(20 * time.Millisecond) // then confirm it is not published twice
	if n := countEvents(pub, j.ID, "canceled"); n != 1 {
		t.Errorf("canceled events = %d, want 1", n)
	}
}

func TestCancelDuringProofreadingDeliversCleanedSubtitle(t *testing.T) {
	started := make(chan struct{})
	q, store, pub := newProofreadQueue(t, &fakeEngine{}, Pipeline{
		ProofreadBytes: func(ctx context.Context, _ []byte, _ func(int, int)) ([]byte, string, error) {
			close(started)
			<-ctx.Done()
			return nil, "", ctx.Err()
		},
	})
	mediaDir := t.TempDir()
	j, _ := q.Submit(Request{MediaPath: filepath.Join(mediaDir, "a.mp4"), OutputMode: OutputSameAsSource, Proofread: true})
	<-started
	waitForStatus(t, store, j.ID, StatusProofreading, 2*time.Second)
	q.Cancel(j.ID)
	canceled := waitForStatus(t, store, j.ID, StatusCanceled, 2*time.Second)
	data, err := os.ReadFile(filepath.Join(mediaDir, "a.srt"))
	if err != nil || string(data) != fakeSRT {
		t.Errorf("delivered = %q, %v; want the cleaned subtitle", data, err)
	}
	for _, want := range []string{"canceled", "un-proofread subtitle was saved"} {
		if !strings.Contains(canceled.Message, want) {
			t.Errorf("Message = %q, want it to contain %q", canceled.Message, want)
		}
	}
	waitForEventCount(t, pub, j.ID, "canceled", 1, 2*time.Second)
	time.Sleep(20 * time.Millisecond) // then confirm it is not published twice
	if n := countEvents(pub, j.ID, "canceled"); n != 1 {
		t.Errorf("canceled events = %d, want 1", n)
	}
	if n := countEvents(pub, j.ID, "done") + countEvents(pub, j.ID, "error"); n != 0 {
		t.Errorf("done/error events = %d, want 0", n)
	}
	assertDirEntries(t, mediaDir, "a.srt")
}

func proofreadJobRequest(dir string) Request {
	return Request{Kind: KindProofread, InputPath: filepath.Join(dir, "in.srt")}
}

func TestProofreadJobWritesFixedAndNeverTouchesInput(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "in.srt"), []byte(fakeSRT), 0o644); err != nil {
		t.Fatal(err)
	}
	var gotIn, gotOut string
	engine := &fakeEngine{}
	q, store, pub := newProofreadQueue(t, engine, Pipeline{
		ProofreadFile: func(ctx context.Context, in, out string, onProgress func(int, int)) (string, error) {
			gotIn, gotOut = in, out
			onProgress(1, 1)
			return "3 cues, 1 changed", os.WriteFile(out, []byte(proofreadSRT), 0o644)
		},
	})
	j, err := q.Submit(proofreadJobRequest(dir))
	if err != nil {
		t.Fatal(err)
	}
	done := waitForStatus(t, store, j.ID, StatusDone, 2*time.Second)
	want := filepath.Join(dir, "in.fixed.srt")
	if gotIn != filepath.Join(dir, "in.srt") || gotOut != want || done.SRTPath != want {
		t.Errorf("in=%q out=%q SRTPath=%q; want out/SRTPath %q", gotIn, gotOut, done.SRTPath, want)
	}
	if !strings.Contains(done.Message, "3 cues, 1 changed") {
		t.Errorf("Message = %q, want the summary", done.Message)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "in.srt")); string(b) != fakeSRT {
		t.Errorf("input was modified: %q", b)
	}
	engine.mu.Lock()
	if len(engine.prefixes) != 0 {
		t.Error("a proofread job must not run the transcription engine")
	}
	engine.mu.Unlock()
	waitForEventCount(t, pub, j.ID, "done", 1, 2*time.Second)
	time.Sleep(20 * time.Millisecond) // then confirm it is not published twice
	if n := countEvents(pub, j.ID, "done"); n != 1 {
		t.Errorf("done events = %d, want 1", n)
	}
	if !strings.Contains(strings.Join(stagesFor(pub, j.ID), ","), "proofreading") {
		t.Error("no proofreading progress event")
	}
}

func TestProofreadJobAllFailedMarksFailedWritesNothing(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "in.srt"), []byte(fakeSRT), 0o644)
	q, store, pub := newProofreadQueue(t, &fakeEngine{}, Pipeline{
		ProofreadFile: func(context.Context, string, string, func(int, int)) (string, error) {
			return "", errors.New("all 4 batches failed")
		},
	})
	j, _ := q.Submit(proofreadJobRequest(dir))
	failed := waitForStatus(t, store, j.ID, StatusFailed, 2*time.Second)
	if !strings.Contains(failed.Error, "all 4 batches failed") {
		t.Errorf("Error = %q", failed.Error)
	}
	assertDirEntries(t, dir, "in.srt")
	waitForEventCount(t, pub, j.ID, "error", 1, 2*time.Second)
	time.Sleep(20 * time.Millisecond) // then confirm it is not published twice
	if n := countEvents(pub, j.ID, "error"); n != 1 {
		t.Errorf("error events = %d, want 1", n)
	}
}

func TestProofreadJobCancelWritesNothing(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "in.srt"), []byte(fakeSRT), 0o644)
	started := make(chan struct{})
	q, store, pub := newProofreadQueue(t, &fakeEngine{}, Pipeline{
		ProofreadFile: func(ctx context.Context, _, _ string, _ func(int, int)) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		},
	})
	j, _ := q.Submit(proofreadJobRequest(dir))
	<-started
	q.Cancel(j.ID)
	waitForStatus(t, store, j.ID, StatusCanceled, 2*time.Second)
	assertDirEntries(t, dir, "in.srt")
	waitForEventCount(t, pub, j.ID, "canceled", 1, 2*time.Second)
	time.Sleep(20 * time.Millisecond) // then confirm it is not published twice
	if n := countEvents(pub, j.ID, "canceled"); n != 1 {
		t.Errorf("canceled events = %d, want 1", n)
	}
}

func TestDuplicateTargetIncludesProofreadOutputs(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	q, _, _ := newProofreadQueue(t, &fakeEngine{delay: 5 * time.Second}, Pipeline{
		ProofreadFile: func(ctx context.Context, _, _ string, _ func(int, int)) (string, error) {
			select {
			case <-block:
			case <-ctx.Done():
			}
			return "", ctx.Err()
		},
	})
	dir := t.TempDir()
	// A transcription writing a.srt blocks a proofread of a.srt (its input is being produced)...
	if _, err := q.Submit(Request{MediaPath: filepath.Join(dir, "a.mp4"), OutputMode: OutputSameAsSource}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Submit(Request{Kind: KindProofread, InputPath: filepath.Join(dir, "a.srt")}); !errors.Is(err, ErrDuplicateTarget) {
		t.Errorf("proofread of an .srt being written: err = %v, want ErrDuplicateTarget", err)
	}
	// ...a proofread job's output blocks a second proofread of the same input...
	if _, err := q.Submit(Request{Kind: KindProofread, InputPath: filepath.Join(dir, "b.srt")}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Submit(Request{Kind: KindProofread, InputPath: filepath.Join(dir, "B.SRT")}); !errors.Is(err, ErrDuplicateTarget) {
		t.Errorf("same proofread output twice: err = %v, want ErrDuplicateTarget", err)
	}
	// ...and a transcription that would overwrite a proofread job's input is busy too.
	if _, err := q.Submit(Request{MediaPath: filepath.Join(dir, "b.mp4"), OutputMode: OutputSameAsSource}); !errors.Is(err, ErrDuplicateTarget) {
		t.Errorf("transcribe over a proofread input: err = %v, want ErrDuplicateTarget", err)
	}
	// An unrelated proofread is fine.
	if _, err := q.Submit(Request{Kind: KindProofread, InputPath: filepath.Join(dir, "c.srt")}); err != nil {
		t.Errorf("unrelated proofread: %v", err)
	}
}

func TestMessageNeverContainsSubtitleText(t *testing.T) {
	const secret = "秘密のセリフ"
	secretSRT := "1\n00:00:00,000 --> 00:00:02,000\n" + secret + "\n\n"
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "in.srt"), []byte(secretSRT), 0o644)
	q, store, pub := newProofreadQueue(t, &fakeEngine{}, Pipeline{
		ProofreadBytes: func(ctx context.Context, src []byte, onProgress func(int, int)) ([]byte, string, error) {
			onProgress(1, 2)
			return []byte(secretSRT), "1 cues, 0 changed", nil
		},
		ProofreadFile: func(ctx context.Context, in, out string, onProgress func(int, int)) (string, error) {
			onProgress(1, 2)
			return "1 cues, 0 changed", os.WriteFile(out, []byte(secretSRT), 0o644)
		},
	})
	a, _ := q.Submit(Request{MediaPath: filepath.Join(t.TempDir(), "a.mp4"), OutputMode: OutputSameAsSource, Proofread: true})
	b, _ := q.Submit(proofreadJobRequest(dir))
	for _, id := range []string{a.ID, b.ID} {
		j := waitForStatus(t, store, id, StatusDone, 2*time.Second)
		if strings.Contains(j.Message, secret) || strings.Contains(j.Error, secret) {
			t.Errorf("job %s leaks subtitle text: message %q error %q", id, j.Message, j.Error)
		}
	}
	pub.mu.Lock()
	defer pub.mu.Unlock()
	for _, e := range pub.events {
		if strings.Contains(fmt.Sprint(e.data), secret) {
			t.Errorf("event %s leaks subtitle text: %v", e.typ, e.data)
		}
	}
}
