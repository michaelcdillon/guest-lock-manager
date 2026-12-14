package slotmap

import (
	"context"
	"fmt"
	"log"
	"time"
)

// ScanStatus reports a background read of a lock's unknown slots.
type ScanStatus struct {
	Running    bool   `json:"running"`
	Done       int    `json:"done"`
	Total      int    `json:"total"`
	Unanswered int    `json:"unanswered"`
	Error      string `json:"error,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

type scan struct {
	status ScanStatus
	cancel context.CancelFunc
}

func (s *Service) scanStatus(lockID string) *ScanStatus {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	sc := s.scans[lockID]
	if sc == nil {
		return nil
	}
	st := sc.status
	return &st
}

// StartScan reads every slot of a lock that Z-Wave JS hasn't cached, one at a
// time, in the background. Each read wakes the lock once; reading also
// refreshes Z-Wave JS's cache, which the slot map reads from.
func (s *Service) StartScan(ctx context.Context, lockID string) (*ScanStatus, error) {
	return s.startScan(ctx, lockID, false, nil)
}

// startScan reads a lock's unknown slots, or every slot when all is set (e.g.
// after the lock deleted its codes and Z-Wave JS's cache is stale). then, if
// set, runs when the scan finishes.
func (s *Service) startScan(ctx context.Context, lockID string, all bool, then func()) (*ScanStatus, error) {
	s.scanMu.Lock()
	if sc := s.scans[lockID]; sc != nil && sc.status.Running {
		st := sc.status
		s.scanMu.Unlock()
		return &st, nil
	}
	s.scanMu.Unlock()

	locks, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	var target *lockData
	for _, l := range locks {
		if l.ID == lockID {
			target = l
		}
	}
	if target == nil {
		return nil, fmt.Errorf("lock not found")
	}
	if !target.Readable {
		return nil, fmt.Errorf("this lock's codes can't be read: %s", target.ReadErr)
	}
	var slots []int
	for slot := 1; slot <= target.Total; slot++ {
		if st, _ := target.lockState(slot); all || st == "unknown" {
			slots = append(slots, slot)
		}
	}

	runCtx, cancel := context.WithCancel(context.Background())
	sc := &scan{status: ScanStatus{Running: len(slots) > 0, Total: len(slots)}, cancel: cancel}
	if len(slots) == 0 {
		sc.status.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		if then != nil {
			go then()
		}
	}
	s.scanMu.Lock()
	s.scans[lockID] = sc
	s.scanMu.Unlock()

	if len(slots) > 0 {
		log.Printf("slotmap: scanning %d unknown slots on %s", len(slots), target.Name)
		go func() {
			s.runScan(runCtx, lockID, target.Name, slots, sc)
			if then != nil {
				then()
			}
		}()
	}
	st := sc.status
	return &st, nil
}

func (s *Service) runScan(ctx context.Context, lockID, name string, slots []int, sc *scan) {
	defer func() {
		s.scanMu.Lock()
		sc.status.Running = false
		sc.status.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		s.scanMu.Unlock()
		log.Printf("slotmap: scan of %s finished (%d/%d, %d unanswered)", name, sc.status.Done, sc.status.Total, sc.status.Unanswered)
	}()
	for _, slot := range slots {
		if ctx.Err() != nil {
			s.scanMu.Lock()
			sc.status.Error = "cancelled"
			s.scanMu.Unlock()
			return
		}
		_, ok, err := s.locks.ReadSlot(ctx, lockID, slot)
		s.scanMu.Lock()
		sc.status.Done++
		if err != nil || !ok {
			sc.status.Unanswered++
		}
		s.scanMu.Unlock()
		// Give the lock's radio a breather between reads.
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// CancelScan stops a running scan.
func (s *Service) CancelScan(lockID string) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if sc := s.scans[lockID]; sc != nil && sc.cancel != nil {
		sc.cancel()
	}
}
