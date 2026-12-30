package browser

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func (s *BrowserStore) CheckBrowserInputCheckpoint(child workdata.Work) error {
	if child.Resume == nil {
		return nil
	}
	report, err := s.Rules.BrowserReport.FromLog(child.Resume.Items)
	if err != nil {
		return err
	}
	if report != nil {
		return workdata.ErrBrowserReported
	}
	return nil
}
