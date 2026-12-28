package odysseus

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Local installs and runs Odysseus on this computer.
type Local interface {
	// URL is where it was last started, or would be.
	URL() string
	Dir() string
	Installed() bool
	// Install downloads and prepares it, and makes its admin account. step is
	// called as each part begins.
	Install(ctx context.Context, user, password string, step func(string)) error
	// Start runs it and returns its address once ready answers.
	Start(ctx context.Context, ready func(url string) bool) (string, error)
	// Stop ends it, unless somebody else started it.
	Stop(ctx context.Context) error
	// Update replaces it with the newest version, keeps its data and starts it.
	// When that fails the former version is back.
	Update(ctx context.Context, ready func(url string) bool, step func(string)) (string, error)
	Version() string
	// Latest compares that with the newest version.
	Latest(ctx context.Context) (Versions, error)
	// UserData lists the chats, documents and the account.
	UserData() []Folder
	// Uninstall removes it, and with data also the chats and the account.
	Uninstall(ctx context.Context, data bool) error
	// KeptData reports the data of an earlier installation.
	KeptData() bool
	// LogLine is the last line the installation wrote.
	LogLine() string
}

// Steps of an installation, in order.
const (
	StepDownload = "download"
	StepPackages = "packages"
	StepAccount  = "account"
	StepData     = "data" // of an update
	StepStart    = "start"
)

// minPassword is PASSWORD_MIN_LENGTH of Odysseus (src/constants.py).
const minPassword = 8

// Versions compares the installed version with the newest one.
type Versions struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	Newer   bool   `json:"newer"`
}

// Folder is a place with data of Odysseus.
type Folder struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// Job is an installation in progress, or how the last one ended.
type Job struct {
	Action  string `json:"action,omitempty"` // install or update
	Running bool   `json:"running"`
	Step    string `json:"step,omitempty"`
	Line    string `json:"line,omitempty"`
	Error   string `json:"error,omitempty"`
}

// LocalStatus is the part of Status about this computer.
type LocalStatus struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Dir       string `json:"dir"`
	Kept      bool   `json:"kept"` // chats and an account of an earlier installation
	Job       Job    `json:"job"`
}

func (s *Service) local() *LocalStatus {
	s.mu.Lock()
	job := s.job
	s.mu.Unlock()
	if job.Running {
		job.Line = s.Local.LogLine()
	}
	return &LocalStatus{Installed: s.Local.Installed() && !job.Running, Version: s.Local.Version(), Dir: s.Local.Dir(), Kept: s.Local.KeptData(), Job: job}
}

func (s *Service) setJob(j Job) {
	s.mu.Lock()
	s.job = j
	s.mu.Unlock()
}

// Install begins an installation and returns; Status tells how it goes. It
// ends with Odysseus running and connected.
func (s *Service) Install(user, password string) error {
	if s.Local == nil {
		return fmt.Errorf("%w: Odysseus cannot be installed here", shared.ErrInvalid)
	}
	user = strings.ToLower(strings.TrimSpace(user))
	switch {
	case user == "" || strings.ContainsAny(user, " \t\r\n\x00"):
		return fmt.Errorf("%w: enter a username without spaces", shared.ErrInvalid)
	// Its setup trims the password, which the sign-in then would not.
	case utf8.RuneCountInString(password) < minPassword || strings.TrimSpace(password) != password || strings.ContainsAny(password, "\r\n\x00"):
		return fmt.Errorf("%w: the password needs at least %d characters and no space at either end", shared.ErrInvalid, minPassword)
	case len(password) > 72:
		return fmt.Errorf("%w: the password is too long", shared.ErrInvalid) // bcrypt's limit
	case s.Local.Installed():
		return fmt.Errorf("%w: Odysseus is already installed in %s", shared.ErrConflict, s.Local.Dir())
	}
	return s.begin("install", StepDownload, func(ctx context.Context, step func(string)) error {
		if err := s.Local.Install(ctx, user, password, step); err != nil {
			return err
		}
		step(StepStart)
		at, err := s.start(ctx)
		if err != nil {
			return err
		}
		return s.Connect(ctx, ConnectInput{URL: at, User: user, Password: password})
	})
}

// Update begins to replace the program with its newest version and returns.
func (s *Service) Update() error {
	if s.Local == nil || !s.Local.Installed() {
		return fmt.Errorf("%w: Odysseus is not installed on this computer", shared.ErrInvalid)
	}
	return s.begin("update", StepDownload, func(ctx context.Context, step func(string)) error {
		at, err := s.Local.Update(ctx, func(at string) bool { return s.Remote.Probe(ctx, at) == nil }, step)
		if err != nil {
			return err
		}
		return s.moved(ctx, at)
	})
}

// begin runs work in the background, one at a time.
func (s *Service) begin(action, step string, work func(context.Context, func(string)) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job.Running {
		return fmt.Errorf("%w: Odysseus is already being installed or updated", shared.ErrConflict)
	}
	s.job = Job{Running: true, Action: action, Step: step}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		err := work(ctx, func(name string) { s.setJob(Job{Running: true, Action: action, Step: name}) })
		j := Job{Action: action}
		if err != nil {
			j.Error = err.Error()
		}
		s.setJob(j)
	}()
	return nil
}

// idle refuses what must not happen during an installation or update.
func (s *Service) idle() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job.Running {
		return fmt.Errorf("%w: Odysseus is being installed or updated. Wait until that has ended", shared.ErrConflict)
	}
	s.job = Job{} // the last failure is no news any more
	return nil
}

// Start runs the installed Odysseus.
func (s *Service) Start(ctx context.Context) error {
	if s.Local == nil || !s.Local.Installed() {
		return fmt.Errorf("%w: Odysseus is not installed on this computer", shared.ErrInvalid)
	}
	if err := s.idle(); err != nil {
		return err
	}
	at, err := s.start(ctx)
	if err != nil {
		return err
	}
	return s.moved(ctx, at)
}

// moved follows Odysseus to another port than last time.
func (s *Service) moved(ctx context.Context, at string) error {
	st, err := s.Store.Load()
	if err != nil || st.URL == "" || st.URL == at {
		return err
	}
	if u, err := url.Parse(st.URL); err != nil || !thisComputer(u.Hostname()) || s.Remote.Probe(ctx, st.URL) == nil {
		return nil
	}
	st.URL = at
	return s.Store.Save(st)
}

func (s *Service) start(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return s.Local.Start(ctx, func(at string) bool { return s.Remote.Probe(ctx, at) == nil })
}

// Stop ends the Odysseus on this computer.
func (s *Service) Stop(ctx context.Context) error {
	if s.Local == nil {
		return errors.New("Odysseus does not run here")
	}
	if err := s.idle(); err != nil {
		return err
	}
	return s.Local.Stop(ctx)
}

// Uninstall ends and removes the Odysseus on this computer.
func (s *Service) Uninstall(ctx context.Context, data bool) error {
	if s.Local == nil {
		return errors.New("Odysseus does not run here")
	}
	if err := s.idle(); err != nil {
		return err
	}
	st, err := s.Store.Load()
	if err != nil {
		return err
	}
	if s.Remote.Probe(ctx, s.Local.URL()) == nil {
		if err := s.Local.Stop(ctx); err != nil {
			return err
		}
	}
	at := s.Local.URL()
	if err := s.Local.Uninstall(ctx, data); err != nil {
		return err
	}
	if st.URL == at {
		return s.Store.Save(State{})
	}
	return nil
}
