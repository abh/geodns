package typeutil

import (
	"fmt"
	"log"
	"strconv"
)

// JSONType names the JSON type of a value decoded by encoding/json into
// an interface value, for use in error messages.
func JSONType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// Bool converts a decoded JSON value to a bool: a bool as it is, the
// strings "true" and "1" as true and any other string as false, and a
// number as true if it is positive. Other types return an error.
func Bool(v any) (bool, error) {
	switch v := v.(type) {
	case bool:
		return v, nil
	case string:
		return v == "true" || v == "1", nil
	case float64:
		return v > 0, nil
	default:
		return false, fmt.Errorf("can't convert %v (%s) to bool", v, JSONType(v))
	}
}

// String converts a decoded JSON value (string or number) to a string.
// Other types return an error.
func String(v any) (string, error) {
	switch v := v.(type) {
	case string:
		return v, nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	default:
		return "", fmt.Errorf("can't convert %v (%s) to string", v, JSONType(v))
	}
}

// Int converts a decoded JSON value (number or numeric string) to an int.
// A number is truncated toward zero. Other types, and strings that aren't
// integers, return an error.
func Int(v any) (int, error) {
	switch v := v.(type) {
	case string:
		i, err := strconv.Atoi(v)
		if err != nil {
			return 0, fmt.Errorf("can't convert %q to integer: %w", v, err)
		}
		return i, nil
	case float64:
		return int(v), nil
	default:
		return 0, fmt.Errorf("can't convert %v (%s) to integer", v, JSONType(v))
	}
}

// ToBool is like Bool, but panics if v can't be converted.
func ToBool(v any) bool {
	rv, err := Bool(v)
	if err != nil {
		log.Println("Can't convert", v, "to bool")
		panic("Can't convert value")
	}
	return rv
}

// ToString is like String, but panics if v can't be converted.
func ToString(v any) string {
	rv, err := String(v)
	if err != nil {
		log.Println("Can't convert", v, "to string")
		panic("Can't convert value")
	}
	return rv
}

// ToInt is like Int, but panics if v can't be converted.
func ToInt(v any) int {
	rv, err := Int(v)
	if err != nil {
		log.Println("Can't convert", v, "to integer")
		panic("Can't convert value")
	}
	return rv
}
