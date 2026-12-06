package cli

import (
	"bytes"
	"context"
	"errors"
	"runtime/debug"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gooze.dev/pkg/gooze/internal/domain"
	"gooze.dev/pkg/gooze/pkg/config"
)

// stubReleases is a ReleaseChecker whose Refresh blocks until release is
// closed (or forever), standing in for a slow or missing network.
type stubReleases struct {
	cachedTag string
	fresh     bool
	latest    string
	release   chan struct{}
	refreshed chan struct{}
}

func newStubReleases(cachedTag string, fresh bool, latest string) *stubReleases {
	return &stubReleases{cachedTag: cachedTag, fresh: fresh, latest: latest, release: make(chan struct{}), refreshed: make(chan struct{}, 1)}
}

func (s *stubReleases) Cached() (string, bool) { return s.cachedTag, s.fresh }

func (s *stubReleases) Refresh(ctx context.Context) (string, error) {
	s.refreshed <- struct{}{}
	select {
	case <-s.release:
		return s.latest, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

type recordingNotifier struct {
	mu      sync.Mutex
	notices []domain.UpdateNotice
	got     chan struct{}
}

func newRecordingNotifier() *recordingNotifier {
	return &recordingNotifier{got: make(chan struct{}, 4)}
}

func (r *recordingNotifier) DisplayUpdateNotice(_ context.Context, notice domain.UpdateNotice) {
	r.mu.Lock()
	r.notices = append(r.notices, notice)
	r.mu.Unlock()
	r.got <- struct{}{}
}

func (r *recordingNotifier) all() []domain.UpdateNotice {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]domain.UpdateNotice(nil), r.notices...)
}

func TestCheckForUpdate_NeverWaitsOnTheNetwork(t *testing.T) {
	// A stale cache triggers a refresh that never completes (dead network).
	checker := newStubReleases("", false, "v1.3.0")

	start := time.Now()
	notice := checkForUpdate(checker, "v1.2.0", nil)

	assert.Nil(t, notice)
	assert.Less(t, time.Since(start), 100*time.Millisecond)

	select {
	case <-checker.refreshed:
	case <-time.After(2 * time.Second):
		t.Fatal("stale cache should start a background refresh")
	}
}

func TestCheckForUpdate_CachedNotice(t *testing.T) {
	checker := newStubReleases("v1.3.0", true, "")
	notifier := newRecordingNotifier()

	notice := checkForUpdate(checker, "v1.2.0", notifier)

	require.NotNil(t, notice)
	assert.Equal(t, domain.UpdateNotice{Current: "v1.2.0", Latest: "v1.3.0"}, *notice)
	assert.Equal(t, []domain.UpdateNotice{*notice}, notifier.all())

	select {
	case <-checker.refreshed:
		t.Fatal("a fresh cache must not refresh")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestCheckForUpdate_RefreshUpdatesRunningUI(t *testing.T) {
	checker := newStubReleases("v1.2.0", false, "v1.4.0")
	notifier := newRecordingNotifier()

	assert.Nil(t, checkForUpdate(checker, "v1.2.0", notifier), "only the cached value is printed at exit")

	close(checker.release)

	select {
	case <-notifier.got:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh result should reach the running UI")
	}

	assert.Equal(t, []domain.UpdateNotice{{Current: "v1.2.0", Latest: "v1.4.0"}}, notifier.all())
}

func TestCheckForUpdate_DevelBuildSkipsEverything(t *testing.T) {
	checker := newStubReleases("v1.3.0", false, "v1.3.0")

	assert.Nil(t, checkForUpdate(checker, "(devel)", nil))

	select {
	case <-checker.refreshed:
		t.Fatal("devel builds must not refresh")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestUpdateCheckEnabled(t *testing.T) {
	root := &cobra.Command{Use: "gooze"}
	run := &cobra.Command{Use: "run"}
	completion := &cobra.Command{Use: "completion"}
	bash := &cobra.Command{Use: "bash"}
	complete := &cobra.Command{Use: cobra.ShellCompRequestCmd}

	root.AddCommand(run, completion, complete)
	completion.AddCommand(bash)

	assert.True(t, updateCheckEnabled(run))
	assert.True(t, updateCheckEnabled(&cobra.Command{Use: "cache"}), "sorts ahead of completion but isn't it")
	assert.False(t, updateCheckEnabled(bash))
	assert.False(t, updateCheckEnabled(complete))

	viper.Set(config.KeyNoUpdateCheck, true)
	t.Cleanup(func() { viper.Set(config.KeyNoUpdateCheck, false) })
	assert.False(t, updateCheckEnabled(run))
}

func TestPrintUpdateNotice(t *testing.T) {
	original := pendingNotice
	t.Cleanup(func() { pendingNotice = original })

	notice := domain.UpdateNotice{Current: "v1.2.0", Latest: "v1.3.0"}

	var buf bytes.Buffer

	pendingNotice = nil
	printUpdateNotice(context.Background(), &buf)
	assert.Empty(t, buf.String())

	pendingNotice = &notice
	printUpdateNotice(context.Background(), &buf)
	assert.Equal(t, notice.String()+"\n", buf.String())

	buf.Reset()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	printUpdateNotice(ctx, &buf)
	assert.Empty(t, buf.String(), "an interrupted command prints nothing")
}

func TestBuildVersion(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	require.True(t, ok)
	require.NotEmpty(t, info.Main.Version, "a test binary is (devel)")

	assert.Equal(t, info.Main.Version, buildVersion())
}

func TestStartUpdateCheck(t *testing.T) {
	savedChecker, savedVersion, savedNotice := releaseChecker, updateVersion, pendingNotice
	t.Cleanup(func() { releaseChecker, updateVersion, pendingNotice = savedChecker, savedVersion, savedNotice })

	updateVersion = func() string { return "v1.0.0" }
	run := &cobra.Command{Use: "run"}

	releaseChecker, pendingNotice = newStubReleases("v1.1.0", true, ""), nil
	startUpdateCheck(run)
	require.NotNil(t, pendingNotice, "a newer release is cached")
	assert.Equal(t, "v1.1.0", pendingNotice.Latest)

	releaseChecker, pendingNotice = nil, nil
	assert.NotPanics(t, func() { startUpdateCheck(run) }, "no checker wired")
	assert.Nil(t, pendingNotice)

	viper.Set(config.KeyNoUpdateCheck, true)
	t.Cleanup(func() { viper.Set(config.KeyNoUpdateCheck, false) })

	releaseChecker, pendingNotice = newStubReleases("v1.1.0", true, ""), nil
	startUpdateCheck(run)
	assert.Nil(t, pendingNotice, "opted out")
}

func TestRefreshRelease(t *testing.T) {
	notices := func(current, cached, latest string, notifier *recordingNotifier) []domain.UpdateNotice {
		checker := newStubReleases(cached, false, latest)
		close(checker.release)

		if notifier == nil {
			refreshRelease(checker, current, cached, nil)

			return nil
		}

		refreshRelease(checker, current, cached, notifier)

		return notifier.all()
	}

	assert.Len(t, notices("v1.0.0", "v1.9.0", "v1.10.0", newRecordingNotifier()), 1, "newer than the cache, though it sorts lower as text")
	assert.Empty(t, notices("v1.0.0", "v1.10.0", "v1.10.0", newRecordingNotifier()), "the cache told already")
	assert.Empty(t, notices("v2.0.0", "v1.0.0", "v1.5.0", newRecordingNotifier()), "older than this build")
	assert.NotPanics(t, func() { notices("v1.0.0", "v1.9.0", "v1.10.0", nil) }, "no running UI")
}

func TestRefreshRelease_BoundsTheLookup(t *testing.T) {
	var left time.Duration

	checker := deadlineChecker(func(ctx context.Context) {
		deadline, ok := ctx.Deadline()
		require.True(t, ok)

		left = time.Until(deadline)
	})

	refreshRelease(checker, "v1.0.0", "v1.0.0", nil)

	assert.InDelta(t, (10 * time.Second).Seconds(), left.Seconds(), 1, "the lookup gets 10 seconds")
}

// deadlineChecker is a ReleaseChecker whose Refresh hands its context to see.
type deadlineChecker func(ctx context.Context)

func (deadlineChecker) Cached() (string, bool) { return "", true }

func (d deadlineChecker) Refresh(ctx context.Context) (string, error) {
	d(ctx)

	return "", errors.New("offline")
}
