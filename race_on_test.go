//go:build race

package miniber

// The race detector makes everything many times slower: the bounds of time are those many times.
const slowdown = 20
