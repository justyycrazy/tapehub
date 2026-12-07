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
