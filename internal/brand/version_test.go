package brand

import "testing"

func TestVersionStep(t *testing.T) {
	if err := ValidateStep("1.0.0", "1.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStepWithPolicy("1.0.1", "1.1.0", true); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		a, b string
		ok   bool
	}{
		{"0.1.0", "0.1.1", true}, {"0.1.1-dev", "0.1.1-nightly.20261204", true},
		{"0.1.0", "1.0.0", false}, {"0.1.0", "0.2.0", false}, {"0.1.0", "0.1.3", false},
	} {
		if err := ValidateStep(tc.a, tc.b); (err == nil) != tc.ok {
			t.Errorf("%s -> %s: %v", tc.a, tc.b, err)
		}
	}
	if err := ValidateStepWithPolicy("0.1.0", "0.2.0", true); err != nil {
		t.Fatal(err)
	}
}

func TestV019_NightlySequenceNumericOrder(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		allow    bool
	}{
		{"0.2.4-nightly.20261210.2", "0.2.4-nightly.20261210.10", true},
		{"0.2.4-nightly.20261210.10", "0.2.4-nightly.20261210.2", false},
		{"0.2.4-nightly.20261210", "0.2.4-nightly.20261210.1", true},
		{"0.2.4-nightly.20261210.1", "0.2.4-nightly.20261210", false},
	} {
		if err := ValidateStep(tc.from, tc.to); (err == nil) != tc.allow {
			t.Errorf("%s -> %s: %v", tc.from, tc.to, err)
		}
	}
}

func TestV012DefaultAndSlowStep(t *testing.T) {
	if DefaultEngineVersion != "1.0.0" {
		t.Fatalf("unexpected default %q", DefaultEngineVersion)
	}
	if err := ValidateStep("0.1.1-dev", "0.1.2-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.3-dev", "0.1.4-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.4-dev", "0.1.5-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.5-dev", "0.1.6-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.6-dev", "0.1.7-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.7-dev", "0.1.8-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.8-dev", "0.1.9-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.9-dev", "0.1.10-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.10-dev", "0.1.11-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.11-dev", "0.1.12-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.12-dev", "0.1.13-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.13-dev", "0.1.14-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.14-dev", "0.1.15-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStepWithPolicy("0.1.15-dev", "0.2.0-dev", true); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.2.0-dev", "0.2.1-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.2.1-dev", "0.2.2-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.2.2-dev", "0.2.3-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.2.3-dev", "0.2.4-dev"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStep("0.1.15-dev", "0.2.0-dev"); err == nil {
		t.Fatal("minor jump without policy accepted")
	}
	if err := ValidateStep("0.1.1-dev", "0.2.0-dev"); err == nil {
		t.Fatal("minor jump accepted")
	}
}
