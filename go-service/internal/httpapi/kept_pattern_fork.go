package httpapi

import (
	"regexp"
	"sync"
)

var keptPatterns sync.Map // expression -> *regexp.Regexp

// keptPattern compiles an expression once, however often it is used. It is for
// the few expressions written in the code, not for ones made from user text.
func keptPattern(expression string) *regexp.Regexp {
	if pattern, ok := keptPatterns.Load(expression); ok {
		return pattern.(*regexp.Regexp)
	}
	pattern := regexp.MustCompile(expression)
	keptPatterns.Store(expression, pattern)
	return pattern
}
