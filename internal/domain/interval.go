package domain

import (
	"fmt"
	"regexp"
	"strconv"
)

var durationRE = regexp.MustCompile(`^P(?:([0-9]+)D|([0-9]+)W|([0-9]+)M)$|^PT(?:([0-9]+)S|([0-9]+)M|([0-9]+)H)$`)

func ValidateInterval(value string) error {
	match := durationRE.FindStringSubmatch(value)
	if match == nil {
		return fmt.Errorf("interval %q is not a supported single-component ISO 8601 duration", value)
	}
	for index, limit := range map[int]int{1: 31, 2: 4, 3: 1, 4: 60, 5: 60, 6: 24} {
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

func IsMinuteInterval(value string) bool {
	switch value {
	case "PT1M", "PT5M", "PT15M", "PT30M", "PT1H":
		return true
	default:
		return false
	}
}
