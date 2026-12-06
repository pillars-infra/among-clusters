package main

import (
	"k8s.io/client-go/rest"
	"testing"
)

func TestReconcilerCannotSpendForegroundTokens(t *testing.T) {
	base := &rest.Config{QPS: 5, Burst: 10}
	foreground, err := kubernetesBudget(base, "TEST_FOREGROUND", 40, 80)
	if err != nil {
		t.Fatal(err)
	}
	background, err := kubernetesBudget(base, "TEST_BACKGROUND", 10, 20)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if !background.RateLimiter.TryAccept() {
			t.Fatal("background burst unexpectedly exhausted")
		}
	}
	if background.RateLimiter.TryAccept() {
		t.Fatal("background escaped its own budget")
	}
	if !foreground.RateLimiter.TryAccept() {
		t.Fatal("background starved signed control traffic")
	}
	if foreground.RateLimiter == background.RateLimiter || base.RateLimiter != nil || base.QPS != 5 || base.Burst != 10 {
		t.Fatal("budgets not independent copies")
	}
}

func TestKubernetesBudgetRejectsUnboundedOrInvalidInputs(t *testing.T) {
	for _, entry := range []struct{ name, value string }{{"QPS", "0"}, {"QPS", "201"}, {"QPS", "NaN"}, {"QPS", "+Inf"}, {"QPS", "invalid"}, {"BURST", "0"}, {"BURST", "401"}, {"BURST", "1.5"}} {
		t.Run(entry.name+entry.value, func(t *testing.T) {
			t.Setenv("TEST_BUDGET_"+entry.name, entry.value)
			if _, err := kubernetesBudget(&rest.Config{}, "TEST_BUDGET", 40, 80); err == nil {
				t.Fatal("unbounded or invalid budget accepted")
			}
		})
	}
	t.Setenv("TEST_CUSTOM_QPS", "25")
	t.Setenv("TEST_CUSTOM_BURST", "50")
	cfg, err := kubernetesBudget(&rest.Config{}, "TEST_CUSTOM", 40, 80)
	if err != nil || cfg.QPS != 25 || cfg.Burst != 50 {
		t.Fatalf("valid budget: %#v %v", cfg, err)
	}
}
