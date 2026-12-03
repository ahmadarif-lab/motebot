package tests

import (
	"testing"

	"github.com/ahmadarif-lab/motebot/internal/config"
)

func TestExampleConfigurationsAreValid(t *testing.T) {
	for _, file := range []string{"../examples/public.json", "../examples/personal.json"} {
		if _, err := config.Load(file); err != nil {
			t.Error(err)
		}
	}
}
