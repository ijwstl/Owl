package kernel

import (
	"context"
	"errors"

	"github.com/owl-agent/owl/core/schedule"
)

// ScheduleService exposes manual and agent-created scheduled task CRUD, execution, and run history.
type ScheduleService struct {
	k *Kernel
}

// NewScheduleService creates a ScheduleService bound to k.
func NewScheduleService(k *Kernel) *ScheduleService {
	return &ScheduleService{k: k}
}

func (s *ScheduleService) List(ctx context.Context) ([]schedule.Task, error) {
	if s.k.Schedules == nil {
		return []schedule.Task{}, nil
	}
	list, err := s.k.Schedules.List(defaultCtx(ctx))
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []schedule.Task{}, nil
	}
	return list, nil
}

func (s *ScheduleService) Get(ctx context.Context, id string) (*schedule.Task, error) {
	if s.k.Schedules == nil {
		return nil, errors.New("schedule manager is not initialized")
	}
	return s.k.Schedules.Get(defaultCtx(ctx), id)
}

func (s *ScheduleService) Create(ctx context.Context, in schedule.CreateTaskInput) (*schedule.Task, error) {
	if s.k.Schedules == nil {
		return nil, errors.New("schedule manager is not initialized")
	}
	return s.k.Schedules.Create(defaultCtx(ctx), in)
}

func (s *ScheduleService) Update(ctx context.Context, id string, in schedule.UpdateTaskInput) (*schedule.Task, error) {
	if s.k.Schedules == nil {
		return nil, errors.New("schedule manager is not initialized")
	}
	return s.k.Schedules.Update(defaultCtx(ctx), id, in)
}

func (s *ScheduleService) SetEnabled(ctx context.Context, id string, enabled bool) (*schedule.Task, error) {
	if s.k.Schedules == nil {
		return nil, errors.New("schedule manager is not initialized")
	}
	return s.k.Schedules.SetEnabled(defaultCtx(ctx), id, enabled)
}

func (s *ScheduleService) Delete(ctx context.Context, id string) error {
	if s.k.Schedules == nil {
		return errors.New("schedule manager is not initialized")
	}
	return s.k.Schedules.Delete(defaultCtx(ctx), id)
}

func (s *ScheduleService) RunNow(ctx context.Context, id string) (*schedule.TaskRun, error) {
	if s.k.Schedules == nil {
		return nil, errors.New("schedule manager is not initialized")
	}
	return s.k.Schedules.RunNow(defaultCtx(ctx), id)
}

func (s *ScheduleService) ListRuns(ctx context.Context, taskID string, limit int) ([]schedule.TaskRun, error) {
	if s.k.Schedules == nil {
		return []schedule.TaskRun{}, nil
	}
	list, err := s.k.Schedules.ListRuns(defaultCtx(ctx), taskID, limit)
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []schedule.TaskRun{}, nil
	}
	return list, nil
}
