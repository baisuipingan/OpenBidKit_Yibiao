package agent

import (
	"context"
	"errors"
)

type StageValidator func(context.Context, string) error

type StageQuestion struct {
	Question      string   `json:"question"`
	Options       []string `json:"options"`
	DefaultAnswer string   `json:"defaultAnswer,omitempty"`
	QuestionID    string   `json:"questionId,omitempty"`
	DeadlineMS    int64    `json:"deadlineMs,omitempty"`
	CustomOption  string   `json:"customOption,omitempty"`
}

type StageAnswer struct {
	Text        string `json:"text"`
	PersistOnly bool   `json:"persistOnly,omitempty"`
	TimedOut    bool   `json:"timedOut,omitempty"`
}

type StagePreparation struct {
	Skip     bool           `json:"skip,omitempty"`
	Prompt   string         `json:"prompt,omitempty"`
	Question *StageQuestion `json:"question,omitempty"`
}

type StagePreparer func(context.Context, string, string, *StageAnswer) (StagePreparation, error)

func (s *Service) PrepareStage(ctx context.Context, sessionID, taskID, stageID string, answer *StageAnswer) (StagePreparation, error, bool) {
	session, ok := s.LookupSession(sessionID)
	if !ok || session.TaskID != taskID || session.stagePreparers[stageID] == nil {
		return StagePreparation{}, nil, false
	}
	preparation, err := session.stagePreparers[stageID](ctx, session.WorkspaceDir, session.SessionID, answer)
	return preparation, err, true
}

func (s *Service) SetStageCallbackURL(callbackURL string) {
	s.stageCallbackURL = callbackURL
}

func (s *Service) ValidateStage(ctx context.Context, sessionID, taskID, stageID string) (error, bool) {
	session, ok := s.LookupSession(sessionID)
	if !ok || session.TaskID != taskID {
		return nil, false
	}
	validate := session.stageValidators[stageID]
	if validate == nil {
		return nil, false
	}
	return validate(ctx, session.WorkspaceDir), true
}

// StopPreviousSession waits until a session from a previous API process can no
// longer read or write the workspace, before the recovered owner reuses it.
func (s *Service) StopPreviousSession(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	err := s.client.cancelAndWait(ctx, sessionID)
	var reply *SidecarError
	if errors.As(err, &reply) && reply.Code == "SESSION_NOT_FOUND" {
		return nil
	}
	if err != nil {
		return err
	}
	err = s.client.Delete(ctx, sessionID)
	if errors.As(err, &reply) && reply.Code == "SESSION_NOT_FOUND" {
		return nil
	}
	return err
}
