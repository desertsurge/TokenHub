package server

import (
	"fmt"
	"time"
)

type quotaPeriodType string

const (
	quotaPeriodDay  quotaPeriodType = "day"
	quotaPeriodWeek quotaPeriodType = "week"
)

type quotaPeriod struct {
	Type      quotaPeriodType
	Timezone  string
	BucketKey string
	Start     time.Time
	End       time.Time
}

func periodFor(instant time.Time, timezone string, kind quotaPeriodType) (quotaPeriod, error) {
	if timezone != "Asia/Shanghai" {
		return quotaPeriod{}, fmt.Errorf("unsupported quota timezone %q", timezone)
	}
	if kind != quotaPeriodDay && kind != quotaPeriodWeek {
		return quotaPeriod{}, fmt.Errorf("unsupported quota period type %q", kind)
	}

	location, err := time.LoadLocation(timezone)
	if err != nil {
		return quotaPeriod{}, fmt.Errorf("load quota timezone %q: %w", timezone, err)
	}
	local := instant.In(location)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	var end time.Time
	var bucketKey string
	if kind == quotaPeriodDay {
		end = start.AddDate(0, 0, 1)
		bucketKey = fmt.Sprintf("%s:day:%s", timezone, start.Format("2006-01-02"))
	} else {
		daysSinceMonday := (int(start.Weekday()) + 6) % 7
		start = start.AddDate(0, 0, -daysSinceMonday)
		end = start.AddDate(0, 0, 7)
		isoYear, isoWeek := local.ISOWeek()
		bucketKey = fmt.Sprintf("%s:week:%04d-W%02d", timezone, isoYear, isoWeek)
	}

	return quotaPeriod{
		Type:      kind,
		Timezone:  timezone,
		BucketKey: bucketKey,
		Start:     start.UTC(),
		End:       end.UTC(),
	}, nil
}
