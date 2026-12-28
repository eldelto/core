package testutils

import (
	"fmt"
	"os"
	"reflect"
	"strings"
)

type TI interface {
	Helper()
	Skip(args ...any)
	Errorf(msg string, args ...any)
	Fatalf(msg string, args ...any)
}

func SkipIntegrationTest(t TI) {
	t.Helper()

	value, _ := os.LookupEnv("INTEGRATION_TESTS")
	if value == "" {
		t.Skip()
	}
}

func AssertEquals(t TI, expected, actual any, title string) {
	t.Helper()

	if !reflect.DeepEqual(expected, actual) {
		t.Errorf("%s should be\n'%#v'\nbut was\n'%#v'", title, expected, actual)
	}
}

func AssertNotEquals(t TI, expected, actual any, title string) {
	t.Helper()

	if reflect.DeepEqual(expected, actual) {
		t.Errorf("%s should not be\n'%#v'\nbut was\n'%#v'", title, expected, actual)
	}
}

func AssertContains[T comparable](t TI, expected T, testee []T, title string) {
	t.Helper()

	for _, actual := range testee {
		if reflect.DeepEqual(expected, actual) {
			return
		}
	}

	t.Errorf("%s did not contain a value '%#v': %#v", title, expected, testee)
}

func AssertContainsAll[T comparable](t TI, expected []T, testee []T, title string) {
	t.Helper()

	// TODO: Think about if this is a good idea or not.
	// AssertEquals(t, len(expected), len(testee), "length of " + title)

	for i := range expected {
		AssertEquals(t, expected[i], testee[i], fmt.Sprintf("%s at index %d", title, i))
	}
}

func AssertStringContains(t TI, expected, testee, title string) {
	t.Helper()

	if !strings.Contains(testee, expected) {
		t.Errorf("%s did not contain the substring '%#v': %#v", title, expected, testee)
	}
}

func AssertNoError(t TI, err error, title string) {
	t.Helper()

	if err != nil {
		t.Fatalf("%s should not return an error but returned %q", title, err)
	}
}

func AssertError(t TI, err error, title string) {
	t.Helper()

	if err == nil {
		t.Errorf("%s should return an error but returned nil", title)
	}
}

func reflectNil(actual any) bool {
	val := reflect.ValueOf(actual)
	return actual == nil || val.Kind() == reflect.Pointer && val.IsNil()
}

func AssertNil(t TI, actual any, title string) {
	t.Helper()

	if !reflectNil(actual) {
		t.Errorf("%s should not be\n'nil'\nbut was\n'%#v'", title, actual)
	}
}

func AssertNotNil(t TI, actual any, title string) {
	t.Helper()

	if reflectNil(actual) {
		t.Errorf("%s should not be\n'nil'\nbut was\n'%#v'", title, actual)
	}
}

func AssertPanic(t TI, f func(), title string) {
	t.Helper()

	defer func() {
		if r := recover(); r == nil {
			t.Errorf("%s should panic but didn't", title)
		}
	}()

	f()
}
