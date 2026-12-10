package domain

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var durationRE = regexp.MustCompile(`^P(?:([0-9]+)D|([0-9]+)W|([0-9]+)M)$|^PT(?:([0-9]+)S|([0-9]+)M|([0-9]+)H)$`)

// intervalLimits 是 durationRE 各捕获组（下标 1..6）对应分量的上限。
var intervalLimits = map[int]int{1: 31, 2: 4, 3: 1, 4: 60, 5: 60, 6: 24}

// intervalComponentNames 把 durationRE 的捕获组下标映射为分量名。
var intervalComponentNames = map[int]string{1: "day", 2: "week", 3: "month", 4: "second", 5: "minute", 6: "hour"}

// IntervalLimits 返回各周期分量的 n 上限，键为分量名。
func IntervalLimits() map[string]int {
	limits := make(map[string]int, len(intervalLimits))
	for index, limit := range intervalLimits {
		limits[intervalComponentNames[index]] = limit
	}
	return limits
}

func ValidateInterval(value string) error {
	match := durationRE.FindStringSubmatch(value)
	if match == nil {
		return fmt.Errorf("interval %q is not a supported single-component ISO 8601 duration", value)
	}
	for index, limit := range intervalLimits {
		if match[index] == "" {
			continue
		}
		number, _ := strconv.Atoi(match[index])
		if number < 1 || number > limit {
			return fmt.Errorf("interval %q exceeds the project maximum of one month", value)
		}
	}
	return nil
}

func IsIntradayInterval(value string) bool {
	return strings.HasPrefix(value, "PT") && ValidateInterval(value) == nil
}
