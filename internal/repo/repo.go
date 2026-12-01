package repo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

var (
	ErrNothingToCommit = errors.New("nothing to commit")
	ErrCommitNotFound  = errors.New("commit not found")
	ErrBlobNotFound    = errors.New("blob not found")
)

// ChangeOp describes the type of staged or committed document change.
type ChangeOp string

const (
	OpAdd    ChangeOp = "add"
	OpModify ChangeOp = "modify"
	OpDelete ChangeOp = "delete"
	OpRename ChangeOp = "rename"
)

// StagedChange represents a single staged change in the staging area or a commit.
type StagedChange struct {
	ID       string    `json:"id"`
	Key      string    `json:"key"`
	Op       ChangeOp  `json:"op"`
	OldID    string    `json:"old_id,omitempty"`
	OldKey   string    `json:"old_key,omitempty"`
	BlobHash string    `json:"blob_hash,omitempty"`
	Size     int64     `json:"size,omitempty"`
	StagedAt time.Time `json:"staged_at"`
}

// TreeEntry is a tracked document snapshot inside a Commit.
type TreeEntry struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	BlobHash string `json:"blob_hash"`
	Size     int64  `json:"size"`
}

// Commit is an immutable local commit recorded by `pagebox commit`.
type Commit struct {
	ID        string               `json:"id"`
	Parent    string               `json:"parent,omitempty"`
	Message   string               `json:"message"`
	Timestamp time.Time            `json:"timestamp"`
	Changes   []StagedChange       `json:"changes"`
	Tree      map[string]TreeEntry `json:"tree"`
}

// RepoState is persisted to ~/.pagebox/commits.json.
type RepoState struct {
	Head       string   `json:"head,omitempty"`
	RemoteHead string   `json:"remote_head,omitempty"`
	Commits    []Commit `json:"commits,omitempty"`
}

// Store manages the local staging area, commit history, and content-addressed blobs under ~/.pagebox/.
type Store struct {
	mu          sync.RWMutex
	dir         string
	objectsDir  string
	stagePath   string
	commitsPath string
	lock        *flock.Flock
	stage       map[string]StagedChange
	state       RepoState
}

// NewStore opens or initializes the repository metadata store in ~/.pagebox/.
func NewStore() (*Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, ".pagebox")
	objectsDir := filepath.Join(dir, "objects")
	if err := os.MkdirAll(objectsDir, 0700); err != nil {
		return nil, err
	}

	s := &Store{
		dir:         dir,
		objectsDir:  objectsDir,
		stagePath:   filepath.Join(dir, "stage.json"),
		commitsPath: filepath.Join(dir, "commits.json"),
		lock:        flock.New(filepath.Join(dir, "repo.lock")),
		stage:       make(map[string]StagedChange),
	}

	if err := s.loadAll(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadAll() error {
	if err := s.loadStage(); err != nil {
		return err
	}
	return s.loadCommits()
}

func (s *Store) loadStage() error {
	f, err := os.Open(s.stagePath)
	if err != nil {
		if os.IsNotExist(err) {
			s.stage = make(map[string]StagedChange)
			return nil
		}
		return err
	}
	defer f.Close()

	var list []StagedChange
	if err := json.NewDecoder(f).Decode(&list); err != nil {
		return fmt.Errorf("corrupt stage.json: %w", err)
	}
	s.stage = make(map[string]StagedChange, len(list))
	for _, c := range list {
		s.stage[c.ID] = c
	}
	return nil
}

func (s *Store) saveStage() error {
	list := make([]StagedChange, 0, len(s.stage))
	for _, c := range s.stage {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return writeJSONAtomic(s.stagePath, list)
}

func (s *Store) loadCommits() error {
	f, err := os.Open(s.commitsPath)
	if err != nil {
		if os.IsNotExist(err) {
			s.state = RepoState{}
			return nil
		}
		return err
	}
	defer f.Close()

	var st RepoState
	if err := json.NewDecoder(f).Decode(&st); err != nil {
		return fmt.Errorf("corrupt commits.json: %w", err)
	}
	s.state = st
	return nil
}

func (s *Store) saveCommits() error {
	return writeJSONAtomic(s.commitsPath, s.state)
}

func writeJSONAtomic(path string, v any) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Store) withLock(fn func() error) error {
	if err := s.lock.Lock(); err != nil {
		return err
	}
	defer s.lock.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadAll(); err != nil {
		return err
	}
	return fn()
}

// --- Blobs -------------------------------------------------------------------

func (s *Store) blobPath(hash string) string {
	return filepath.Join(s.objectsDir, hash)
}

// WriteBlob stores bytes in the content-addressed object store and returns its sha256 hex hash and size.
func (s *Store) WriteBlob(data []byte) (string, int64, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	dst := s.blobPath(hash)
	if _, err := os.Stat(dst); err == nil {
		return hash, int64(len(data)), nil
	}
	if err := os.MkdirAll(s.objectsDir, 0700); err != nil {
		return "", 0, err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return "", 0, err
	}
	return hash, int64(len(data)), nil
}

// WriteBlobFromFile copies a file into the content-addressed object store and returns its sha256 hex hash and size.
func (s *Store) WriteBlobFromFile(path string) (string, int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	return s.WriteBlob(data)
}

// ReadBlob reads a stored blob by its sha256 hash.
func (s *Store) ReadBlob(hash string) ([]byte, error) {
	if hash == "" {
		return nil, ErrBlobNotFound
	}
	data, err := os.ReadFile(s.blobPath(hash))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrBlobNotFound
		}
		return nil, err
	}
	return data, nil
}

// OpenBlob opens a stored blob for streaming reads (e.g., uploading to S3).
func (s *Store) OpenBlob(hash string) (*os.File, int64, error) {
	if hash == "" {
		return nil, 0, ErrBlobNotFound
	}
	f, err := os.Open(s.blobPath(hash))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, ErrBlobNotFound
		}
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, fi.Size(), nil
}

// HasBlob reports whether a blob exists in the local object store.
func (s *Store) HasBlob(hash string) bool {
	if hash == "" {
		return false
	}
	_, err := os.Stat(s.blobPath(hash))
	return err == nil
}

// --- Staging Area ------------------------------------------------------------

// Stage records or replaces a staged change for change.ID.
func (s *Store) Stage(change StagedChange) error {
	if change.StagedAt.IsZero() {
		change.StagedAt = time.Now()
	}
	return s.withLock(func() error {
		s.stage[change.ID] = change
		return s.saveStage()
	})
}

// Unstage removes a staged change by document ID.
func (s *Store) Unstage(id string) error {
	return s.withLock(func() error {
		delete(s.stage, id)
		return s.saveStage()
	})
}

// ClearStage empties the staging area.
func (s *Store) ClearStage() error {
	return s.withLock(func() error {
		s.stage = make(map[string]StagedChange)
		return s.saveStage()
	})
}

// Staged returns all currently staged changes sorted by ID.
func (s *Store) Staged() []StagedChange {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadStage()
	out := make([]StagedChange, 0, len(s.stage))
	for _, c := range s.stage {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// GetStaged looks up a staged change by ID.
func (s *Store) GetStaged(id string) (StagedChange, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadStage()
	c, ok := s.stage[id]
	return c, ok
}

// --- Commits -----------------------------------------------------------------

// HeadID returns the current HEAD commit ID (empty if no commits exist).
func (s *Store) HeadID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadCommits()
	return s.state.Head
}

// RemoteHeadID returns the last pushed commit ID (empty if never pushed).
func (s *Store) RemoteHeadID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadCommits()
	return s.state.RemoteHead
}

// Commits returns all commits in chronological order (oldest first).
func (s *Store) Commits() []Commit {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadCommits()
	out := make([]Commit, len(s.state.Commits))
	copy(out, s.state.Commits)
	return out
}

// HeadCommit returns the current HEAD commit, if one exists.
func (s *Store) HeadCommit() (Commit, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadCommits()
	return s.findCommitLocked(s.state.Head)
}

// RemoteHeadCommit returns the last pushed commit, if one exists.
func (s *Store) RemoteHeadCommit() (Commit, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadCommits()
	return s.findCommitLocked(s.state.RemoteHead)
}

// GetCommit looks up a commit by exact ID, prefix, "HEAD", or "HEAD~N".
func (s *Store) GetCommit(ref string) (Commit, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadCommits()
	return s.resolveRefLocked(ref)
}

func (s *Store) findCommitLocked(id string) (Commit, bool) {
	if id == "" {
		return Commit{}, false
	}
	for _, c := range s.state.Commits {
		if c.ID == id {
			return c, true
		}
	}
	return Commit{}, false
}

func (s *Store) resolveRefLocked(ref string) (Commit, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" || ref == "HEAD" {
		return s.findCommitLocked(s.state.Head)
	}
	if strings.HasPrefix(ref, "HEAD~") {
		var n int
		if _, err := fmt.Sscanf(ref, "HEAD~%d", &n); err == nil && n >= 0 {
			cur, ok := s.findCommitLocked(s.state.Head)
			if !ok {
				return Commit{}, false
			}
			for i := 0; i < n; i++ {
				if cur.Parent == "" {
					return Commit{}, false
				}
				cur, ok = s.findCommitLocked(cur.Parent)
				if !ok {
					return Commit{}, false
				}
			}
			return cur, true
		}
	}
	if ref == "HEAD^" {
		return s.resolveRefLocked("HEAD~1")
	}
	var matched *Commit
	for i := range s.state.Commits {
		if strings.HasPrefix(s.state.Commits[i].ID, ref) {
			if matched != nil {
				return Commit{}, false // ambiguous prefix
			}
			matched = &s.state.Commits[i]
		}
	}
	if matched != nil {
		return *matched, true
	}
	return Commit{}, false
}

// UnpushedCommits returns commits after RemoteHead up to Head in chronological order.
func (s *Store) UnpushedCommits() []Commit {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_ = s.loadCommits()
	if s.state.Head == "" || s.state.Head == s.state.RemoteHead {
		return nil
	}
	// Walk backwards from Head to RemoteHead (or root).
	var chain []Commit
	curID := s.state.Head
	for curID != "" && curID != s.state.RemoteHead {
		c, ok := s.findCommitLocked(curID)
		if !ok {
			break
		}
		chain = append(chain, c)
		curID = c.Parent
	}
	// Reverse to chronological order.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// CreateCommit creates a new commit from the current staging area, updates HEAD, and clears the stage.
// baseTree provides the starting snapshot of tracked documents (typically HEAD.Tree merged with any synced index entries).
func (s *Store) CreateCommit(message string, baseTree map[string]TreeEntry) (Commit, error) {
	var created Commit
	err := s.withLock(func() error {
		if len(s.stage) == 0 {
			return ErrNothingToCommit
		}

		changes := make([]StagedChange, 0, len(s.stage))
		for _, c := range s.stage {
			changes = append(changes, c)
		}
		sort.Slice(changes, func(i, j int) bool { return changes[i].ID < changes[j].ID })

		tree := make(map[string]TreeEntry, len(baseTree))
		for k, v := range baseTree {
			tree[k] = v
		}
		if head, ok := s.findCommitLocked(s.state.Head); ok {
			for k, v := range head.Tree {
				if _, exists := tree[k]; !exists {
					tree[k] = v
				}
			}
		}

		for _, c := range changes {
			switch c.Op {
			case OpAdd, OpModify:
				tree[c.ID] = TreeEntry{
					ID:       c.ID,
					Key:      c.Key,
					BlobHash: c.BlobHash,
					Size:     c.Size,
				}
			case OpDelete:
				delete(tree, c.ID)
			case OpRename:
				delete(tree, c.OldID)
				tree[c.ID] = TreeEntry{
					ID:       c.ID,
					Key:      c.Key,
					BlobHash: c.BlobHash,
					Size:     c.Size,
				}
			}
		}

		now := time.Now().UTC()
		commitID := computeCommitID(s.state.Head, now, message, changes)
		created = Commit{
			ID:        commitID,
			Parent:    s.state.Head,
			Message:   message,
			Timestamp: now,
			Changes:   changes,
			Tree:      tree,
		}

		s.state.Commits = append(s.state.Commits, created)
		s.state.Head = created.ID
		s.stage = make(map[string]StagedChange)

		if err := s.saveCommits(); err != nil {
			return err
		}
		return s.saveStage()
	})
	return created, err
}

// MarkPushed records commitID as the latest pushed commit (origin).
func (s *Store) MarkPushed(commitID string) error {
	return s.withLock(func() error {
		s.state.RemoteHead = commitID
		return s.saveCommits()
	})
}

// ResetHead moves HEAD to targetRef.
// If mode is "soft", changes between target and old HEAD are placed back into the staging area.
// If mode is "mixed" or "hard", the staging area is cleared.
// Returns the target commit (zero value if reset to before initial commit).
func (s *Store) ResetHead(targetRef string, mode string) (Commit, error) {
	var target Commit
	err := s.withLock(func() error {
		c, ok := s.resolveRefLocked(targetRef)
		if !ok {
			return ErrCommitNotFound
		}
		target = c

		if mode == "soft" {
			// Collect changes from target -> current HEAD and put them in stage.
			oldHead, hasHead := s.findCommitLocked(s.state.Head)
			if hasHead && oldHead.ID != target.ID {
				// Diff target.Tree -> oldHead.Tree into stage.
				for id, te := range oldHead.Tree {
					oldTe, existed := target.Tree[id]
					if !existed {
						s.stage[id] = StagedChange{
							ID:       te.ID,
							Key:      te.Key,
							Op:       OpAdd,
							BlobHash: te.BlobHash,
							Size:     te.Size,
							StagedAt: time.Now(),
						}
					} else if oldTe.BlobHash != te.BlobHash || oldTe.Key != te.Key {
						s.stage[id] = StagedChange{
							ID:       te.ID,
							Key:      te.Key,
							Op:       OpModify,
							BlobHash: te.BlobHash,
							Size:     te.Size,
							StagedAt: time.Now(),
						}
					}
				}
				for id, oldTe := range target.Tree {
					if _, exists := oldHead.Tree[id]; !exists {
						s.stage[id] = StagedChange{
							ID:       oldTe.ID,
							Key:      oldTe.Key,
							Op:       OpDelete,
							StagedAt: time.Now(),
						}
					}
				}
			}
		} else {
			s.stage = make(map[string]StagedChange)
		}

		// Truncate commits after target in linear history so log reflects new HEAD.
		var kept []Commit
		for _, cm := range s.state.Commits {
			kept = append(kept, cm)
			if cm.ID == target.ID {
				break
			}
		}
		s.state.Commits = kept
		s.state.Head = target.ID

		if err := s.saveCommits(); err != nil {
			return err
		}
		return s.saveStage()
	})
	return target, err
}

func computeCommitID(parent string, ts time.Time, message string, changes []StagedChange) string {
	h := sha256.New()
	io.WriteString(h, parent)
	io.WriteString(h, "\n")
	io.WriteString(h, ts.Format(time.RFC3339Nano))
	io.WriteString(h, "\n")
	io.WriteString(h, message)
	for _, c := range changes {
		io.WriteString(h, "\n")
		io.WriteString(h, string(c.Op)+":"+c.OldID+":"+c.ID+":"+c.Key+":"+c.BlobHash)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}
