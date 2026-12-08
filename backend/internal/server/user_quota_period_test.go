package server

import (
	"testing"
	"time"
)

func TestUserQuotaDayPeriodUsesShanghaiMidnight(t *testing.T) {
	cases := []struct {
		name      string
		instant   time.Time
		bucketKey string
		start     time.Time
		end       time.Time
	}{
		{
			name:      "before-midnight",
			instant:   time.Date(2026, 12, 7, 15, 59, 59, 0, time.UTC),
			bucketKey: "Asia/Shanghai:day:2026-12-07",
			start:     time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC),
			end:       time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC),
		},
		{
			name:      "at-midnight",
			instant:   time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC),
			bucketKey: "Asia/Shanghai:day:2026-12-08",
			start:     time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC),
			end:       time.Date(2026, 12, 8, 16, 0, 0, 0, time.UTC),
		},
		{
			name:      "month-end",
			instant:   time.Date(2026, 3, 31, 16, 0, 0, 0, time.UTC),
			bucketKey: "Asia/Shanghai:day:2026-04-01",
			start:     time.Date(2026, 3, 31, 16, 0, 0, 0, time.UTC),
			end:       time.Date(2026, 4, 1, 16, 0, 0, 0, time.UTC),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			period, err := periodFor(testCase.instant, "Asia/Shanghai", quotaPeriodDay)
			if err != nil {
				t.Fatal(err)
			}
			if period.Type != quotaPeriodDay || period.Timezone != "Asia/Shanghai" || period.BucketKey != testCase.bucketKey || !period.Start.Equal(testCase.start) || !period.End.Equal(testCase.end) {
				t.Fatalf("period = %+v, want bucket %q start %s end %s", period, testCase.bucketKey, testCase.start, testCase.end)
			}
			if period.Start.Location() != time.UTC || period.End.Location() != time.UTC {
				t.Fatalf("period boundaries must be persisted as UTC instants: %+v", period)
			}
		})
	}
}

func TestUserQuotaWeekPeriodUsesISOYearAndMondayBoundary(t *testing.T) {
	cases := []struct {
		name      string
		instant   time.Time
		bucketKey string
		start     time.Time
		end       time.Time
	}{
		{
			name:      "iso-week-53",
			instant:   time.Date(2021, 1, 3, 15, 59, 59, 0, time.UTC),
			bucketKey: "Asia/Shanghai:week:2020-W53",
			start:     time.Date(2020, 12, 27, 16, 0, 0, 0, time.UTC),
			end:       time.Date(2021, 1, 3, 16, 0, 0, 0, time.UTC),
		},
		{
			name:      "next-iso-week",
			instant:   time.Date(2021, 1, 3, 16, 0, 0, 0, time.UTC),
			bucketKey: "Asia/Shanghai:week:2021-W01",
			start:     time.Date(2021, 1, 3, 16, 0, 0, 0, time.UTC),
			end:       time.Date(2021, 1, 10, 16, 0, 0, 0, time.UTC),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			period, err := periodFor(testCase.instant, "Asia/Shanghai", quotaPeriodWeek)
			if err != nil {
				t.Fatal(err)
			}
			if period.Type != quotaPeriodWeek || period.Timezone != "Asia/Shanghai" || period.BucketKey != testCase.bucketKey || !period.Start.Equal(testCase.start) || !period.End.Equal(testCase.end) {
				t.Fatalf("period = %+v, want bucket %q start %s end %s", period, testCase.bucketKey, testCase.start, testCase.end)
			}
		})
	}
}

func TestUserQuotaPeriodIgnoresCallerTimezone(t *testing.T) {
	instant := time.Date(2026, 12, 7, 16, 30, 0, 0, time.UTC)
	clientLocation := time.FixedZone("client", -5*60*60)
	utcPeriod, err := periodFor(instant, "Asia/Shanghai", quotaPeriodDay)
	if err != nil {
		t.Fatal(err)
	}
	clientPeriod, err := periodFor(instant.In(clientLocation), "Asia/Shanghai", quotaPeriodDay)
	if err != nil {
		t.Fatal(err)
	}
	if utcPeriod != clientPeriod {
		t.Fatalf("caller timezone changed the period: UTC %+v, client %+v", utcPeriod, clientPeriod)
	}
}

func TestUserQuotaPeriodRejectsUnsupportedTimezoneAndType(t *testing.T) {
	instant := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	for _, testCase := range []struct {
		name     string
		timezone string
		kind     quotaPeriodType
	}{
		{name: "wrong-timezone", timezone: "UTC", kind: quotaPeriodDay},
		{name: "unknown-type", timezone: "Asia/Shanghai", kind: quotaPeriodType("month")},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := periodFor(instant, testCase.timezone, testCase.kind); err == nil {
				t.Fatal("unsupported quota period must fail closed")
			}
		})
	}
}
