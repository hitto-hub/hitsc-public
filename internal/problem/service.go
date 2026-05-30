package problem

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/hitto/hitsc/internal/config"
	"github.com/hitto/hitsc/internal/execx"
	"github.com/hitto/hitsc/internal/model"
	"github.com/hitto/hitsc/internal/safety"
	"github.com/hitto/hitsc/internal/store"
)

type Service struct {
	Config config.Config
	Store  *store.Store
}

func NewService(cfg config.Config, st *store.Store) Service {
	return Service{Config: cfg, Store: st}
}

func (s Service) Load(id string) (*model.Problem, error) {
	if err := safety.ValidateID("problem_id", id); err != nil {
		return nil, err
	}
	dir, err := safety.SafeJoin(s.Config.ProblemsDir(), id)
	if err != nil {
		return nil, err
	}
	p, err := model.LoadProblem(filepath.Join(dir, "problem.yaml"))
	if err != nil {
		return nil, err
	}
	if p.ID != id {
		return nil, fmt.Errorf("problem.yaml id %q does not match directory %q", p.ID, id)
	}
	p.ProblemDir = dir
	return p, nil
}

func (s Service) List() ([]*model.Problem, error) {
	entries, err := os.ReadDir(s.Config.ProblemsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var problems []*model.Problem
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if err := safety.ValidateID("problem_id", entry.Name()); err != nil {
			continue
		}
		p, err := s.Load(entry.Name())
		if err != nil {
			return nil, err
		}
		problems = append(problems, p)
	}
	sort.Slice(problems, func(i, j int) bool {
		return problems[i].ID < problems[j].ID
	})
	return problems, nil
}

func (s Service) Build(id string) (*model.Problem, error) {
	p, err := s.Load(id)
	if err != nil {
		return nil, err
	}
	buildScript := filepath.Join(p.ProblemDir, "scripts", "build.sh")
	if st, err := os.Stat(buildScript); err == nil && !st.IsDir() {
		if _, err := execx.Run(30*time.Minute, buildScript, p.ProblemDir); err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(p.Image.RootFSTemplate); err != nil {
		return nil, fmt.Errorf("rootfs template is not available after build: %w", err)
	}
	if s.Store != nil {
		if err := s.Store.UpsertProblem(p); err != nil {
			return nil, err
		}
	}
	return p, nil
}
