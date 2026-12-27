package main

import (
	"errors"
	"strings"
	"testing"
)

func TestFirstTurnSkipDoesNotProbe(t *testing.T) {
	scope, err := resolveFirstTurnVerifyScope(func(string) string { return "" })
	if err != nil || scope.Mode != firstTurnSkip || scope.SessionPrefix != "" {
		t.Fatalf("skip scope: %+v %v", scope, err)
	}
	probed := false
	delivered := false
	err = runTrioDeliveryGate(scope, nil, func() error {
		probed = true
		return nil
	}, func() error { return nil }, func() error {
		delivered = true
		return nil
	}, func() error { return nil }, func() error { return nil })
	if err != nil || probed || !delivered {
		t.Fatalf("ordinary window probed=%v delivered=%v err=%v", probed, delivered, err)
	}
}

func TestFirstTurnSingleVariableBindsPrefix(t *testing.T) {
	scope, err := resolveFirstTurnVerifyScope(func(key string) string {
		if key == "GROK_WINDOW_TASK" {
			return "task-window-01"
		}
		return ""
	})
	if err != nil || scope.Mode != firstTurnBound || scope.SessionPrefix != "task-window-01" || scope.Source != "GROK_WINDOW_TASK" {
		t.Fatalf("window task scope: %+v %v", scope, err)
	}
	bus, err := resolveFirstTurnVerifyScope(func(key string) string {
		if key == "TONGTOU_BUS_SESSION" {
			return "tongtou-win-01"
		}
		return ""
	})
	if err != nil || bus.Source != "TONGTOU_BUS_SESSION" || bus.SessionPrefix != "tongtou-win-01" {
		t.Fatalf("bus scope: %+v %v", bus, err)
	}
}

func TestFirstTurnConflictAndIllegalIDsBlock(t *testing.T) {
	_, err := resolveFirstTurnVerifyScope(func(key string) string {
		switch key {
		case "GROK_WINDOW_TASK":
			return "task-alpha"
		case "TONGTOU_BUS_SESSION":
			return "task-beta"
		default:
			return ""
		}
	})
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("conflict: %v", err)
	}
	for _, raw := range []string{"   ", "bad id", "inject;rm", "a", "has\nline"} {
		_, err = resolveFirstTurnVerifyScope(func(key string) string {
			if key == "TONGTOU_BUS_SESSION" {
				return raw
			}
			return ""
		})
		if err == nil {
			t.Fatalf("accepted illegal id %q", raw)
		}
	}
}

func TestFactoryVerifyFailureBlocksDeliverAndAttach(t *testing.T) {
	var order []string
	err := runTrioDeliveryGate(firstTurnScope{Mode: firstTurnBound, SessionPrefix: "task-alpha"}, nil,
		func() error { order = append(order, "probe"); return nil },
		func() error { order = append(order, "factory"); return errors.New("wrong model") },
		func() error { order = append(order, "deliver"); return nil },
		func() error { order = append(order, "attach"); return nil },
		func() error { order = append(order, "rollback"); return nil },
	)
	if err == nil || strings.Join(order, ",") != "factory,rollback" {
		t.Fatalf("order=%v err=%v", order, err)
	}
}

func TestConflictRollsBackWithoutProbeOrDeliver(t *testing.T) {
	var order []string
	err := runTrioDeliveryGate(firstTurnScope{}, errors.New("first-turn conflict"),
		func() error { order = append(order, "probe"); return nil },
		func() error { order = append(order, "factory"); return nil },
		func() error { order = append(order, "deliver"); return nil },
		func() error { order = append(order, "attach"); return nil },
		func() error { order = append(order, "rollback"); return nil },
	)
	if err == nil || strings.Join(order, ",") != "rollback" {
		t.Fatalf("order=%v err=%v", order, err)
	}
}
