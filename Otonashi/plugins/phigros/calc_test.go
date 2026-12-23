package phigros

import (
	"math"
	"strings"
	"testing"
)

func TestCalcRKSBoundariesAndGrades(t *testing.T) {
	tests := []struct {
		name      string
		diff      float64
		acc       float64
		wantRKS   float64
		wantGrade string
		wantErr   error
	}{
		{name: "100% phi", diff: 15.5, acc: 100, wantRKS: 15.5, wantGrade: "φ"},
		{name: "96% V boundary", diff: 15.0, acc: 96, wantRKS: math.Pow((96.0-55.0)/45.0, 2) * 15.0, wantGrade: "V"},
		{name: "92% S boundary", diff: 15.0, acc: 92, wantRKS: math.Pow((92.0-55.0)/45.0, 2) * 15.0, wantGrade: "S"},
		{name: "88% A boundary", diff: 14.0, acc: 88, wantRKS: math.Pow((88.0-55.0)/45.0, 2) * 14.0, wantGrade: "A"},
		{name: "82% B boundary", diff: 13.0, acc: 82, wantRKS: math.Pow((82.0-55.0)/45.0, 2) * 13.0, wantGrade: "B"},
		{name: "70% C boundary", diff: 15.0, acc: 70, wantRKS: math.Pow((70.0-55.0)/45.0, 2) * 15.0, wantGrade: "C"},
		{name: "69.99% F zero", diff: 15.0, acc: 69.99, wantRKS: 0, wantGrade: "F"},
		{name: "0% F zero", diff: 1.0, acc: 0, wantRKS: 0, wantGrade: "F"},
		{name: "diff min", diff: 1.0, acc: 100, wantRKS: 1.0, wantGrade: "φ"},
		{name: "diff max", diff: 18.0, acc: 100, wantRKS: 18.0, wantGrade: "φ"},
		{name: "diff below min", diff: 0.99, acc: 99, wantErr: errConstantRange},
		{name: "diff above max", diff: 18.01, acc: 99, wantErr: errConstantRange},
		{name: "diff NaN", diff: math.NaN(), acc: 99, wantErr: errConstantRange},
		{name: "acc negative", diff: 15.0, acc: -0.01, wantErr: errACCRange},
		{name: "acc above 100", diff: 15.0, acc: 100.01, wantErr: errACCRange},
		{name: "acc Inf", diff: 15.0, acc: math.Inf(1), wantErr: errACCRange},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rks, grade, err := calcRKS(tc.diff, tc.acc)
			if tc.wantErr != nil {
				if err != tc.wantErr {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if math.Abs(rks-tc.wantRKS) > 1e-9 {
				t.Fatalf("rks = %.10f, want %.10f", rks, tc.wantRKS)
			}
			if grade != tc.wantGrade {
				t.Fatalf("grade = %q, want %q", grade, tc.wantGrade)
			}
		})
	}
}

func TestReverseRKSBoundaries(t *testing.T) {
	acc, possible, below, err := reverseRKS(15.5, 15.5)
	if err != nil || !possible || below || math.Abs(acc-100.0) > 1e-9 {
		t.Fatalf("target==diff: acc=%v possible=%v below=%v err=%v", acc, possible, below, err)
	}

	_, possible, _, err = reverseRKS(15.5, 15.51)
	if err != nil || possible {
		t.Fatalf("target>diff: possible=%v err=%v, want false/nil", possible, err)
	}

	// Exact 70% threshold: diff / 9.
	acc, possible, below, err = reverseRKS(15.0, 15.0/9.0)
	if err != nil || !possible || below || math.Abs(acc-70.0) > 1e-9 {
		t.Fatalf("70%% boundary: acc=%v possible=%v below=%v err=%v", acc, possible, below, err)
	}

	// Below 70% threshold reports belowThreshold=true.
	acc, possible, below, err = reverseRKS(15.0, 1.0)
	if err != nil || !possible || !below || acc >= 70.0 {
		t.Fatalf("below threshold: acc=%v possible=%v below=%v err=%v", acc, possible, below, err)
	}

	// Zero target RKS.
	acc, possible, below, err = reverseRKS(15.0, 0)
	if err != nil || !possible || !below || math.Abs(acc-55.0) > 1e-9 {
		t.Fatalf("zero target: acc=%v possible=%v below=%v err=%v", acc, possible, below, err)
	}

	// Out-of-range inputs.
	if _, _, _, err := reverseRKS(0.5, 0.2); err != errConstantRange {
		t.Fatalf("diff<1 err = %v", err)
	}
	if _, _, _, err := reverseRKS(19.0, 15.0); err != errConstantRange {
		t.Fatalf("diff>18 err = %v", err)
	}
	if _, _, _, err := reverseRKS(15.0, -1.0); err != errTargetRKSRange {
		t.Fatalf("negative target err = %v", err)
	}
	if _, _, _, err := reverseRKS(15.0, math.NaN()); err != errTargetRKSRange {
		t.Fatalf("NaN target err = %v", err)
	}
}

func TestFormatCalcAndReverseRKS(t *testing.T) {
	got := formatCalcRKS("15.5", "100%")
	if !strings.Contains(got, "15.5000") || !strings.Contains(got, "φ") {
		t.Fatalf("100%% format = %q", got)
	}
	got = formatCalcRKS("15", "69.99")
	if !strings.Contains(got, "0.0000") || !strings.Contains(got, "低于 70%") || !strings.Contains(got, "F") {
		t.Fatalf("69.99 format = %q", got)
	}
	if out := formatCalcRKS("abc", "99"); !strings.Contains(out, "定数格式无效") {
		t.Fatalf("bad diff = %q", out)
	}
	if out := formatCalcRKS("15", "101%"); !strings.Contains(out, "ACC 超出范围") {
		t.Fatalf("acc>100 = %q", out)
	}

	got = formatReverseRKS("15", "16")
	if !strings.Contains(got, "无法达成") {
		t.Fatalf("target>diff format = %q", got)
	}
	got = formatReverseRKS("15", "15")
	if !strings.Contains(got, "100.00%") || !strings.Contains(got, "φ") {
		t.Fatalf("target==diff format = %q", got)
	}
	got = formatReverseRKS("15", "1.0")
	if !strings.Contains(got, "70.00%") {
		t.Fatalf("below-threshold reverse format = %q", got)
	}
}
