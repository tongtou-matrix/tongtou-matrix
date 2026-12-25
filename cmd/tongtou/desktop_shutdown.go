package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

var errDesktopBusinessUnconfirmed = errors.New("desktop-core: business drain unconfirmed")

func desktopParentCtx(opts desktopCoreRuntimeOpts) context.Context {
	if opts.Parent != nil {
		return opts.Parent
	}
	return context.Background()
}

func (s *desktopCoreServer) businessStopped() bool {
	s.mu.Lock()
	done := s.drainDone
	s.mu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (s *desktopCoreServer) shutdownBusiness(deadline time.Time) error {
	s.mu.Lock()
	if s.drainStarted {
		done := s.drainDone
		s.mu.Unlock()
		if done != nil {
			<-done
		}
		s.mu.Lock()
		err := s.drainErr
		s.mu.Unlock()
		return err
	}
	s.drainStarted = true
	done := make(chan struct{})
	s.drainDone = done
	cancel := s.shutdownCancel
	s.shutdownCancel = nil
	app := s.app
	s.mu.Unlock()
	s.setState(CoreStateDraining)
	if cancel != nil {
		cancel()
	}
	if s.streams != nil {
		s.streams.CloseAllStreams()
	}
	var err error
	if app != nil {
		err = app.controls.shutdownBounded(deadline)
	}
	s.mu.Lock()
	s.drainErr = err
	s.mu.Unlock()
	close(done)
	return err
}

func (h *controlHub) shutdownBounded(deadline time.Time) error {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.stop(stopTarget{global: true, reason: "server_shutdown"})
	done := make(chan struct{})
	go func() {
		h.jobs.Wait()
		close(done)
	}()
	if deadline.IsZero() {
		<-done
		return nil
	}
	if !time.Now().Before(deadline) {
		select {
		case <-done:
			return nil
		default:
			return errDesktopBusinessUnconfirmed
		}
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errDesktopBusinessUnconfirmed
	}
}

func readServeErr(serveErr <-chan error, dl time.Time) error {
	wait := time.Until(dl)
	if wait < 0 {
		wait = 0
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case err := <-serveErr:
		return err
	case <-timer.C:
		return nil
	}
}

func finishDesktopCoreDrain(core *desktopCoreServer, httpSrv *http.Server, serveErr <-chan error, knownServe error, haveServe bool, dl time.Time) error {
	if dl.IsZero() {
		dl = time.Now()
	}
	bizErr := core.shutdownBusiness(dl)
	gracefulEnd := dl
	if rem := time.Until(dl); rem > 40*time.Millisecond {
		gracefulEnd = dl.Add(-30 * time.Millisecond)
	}
	shutCtx, cancel := context.WithDeadline(context.Background(), gracefulEnd)
	shutErr := httpSrv.Shutdown(shutCtx)
	cancel()
	var serveProblem error
	if haveServe {
		serveProblem = knownServe
	} else {
		serveProblem = readServeErr(serveErr, dl)
	}
	if shutErr != nil {
		_ = httpSrv.Close()
		core.recordAudit("drain_forced_close:" + shutErr.Error())
		core.setState(CoreStateExit)
		return fmt.Errorf("%w", errors.Join(ErrDesktopDrainForcedClose, bizErr, shutErr, serveProblem))
	}
	if bizErr == nil {
		core.setState(CoreStateCoreStopped)
	}
	core.setState(CoreStateExit)
	return errors.Join(bizErr, serveProblem)
}
