//go:build !unix

package guard

// openNonblock is nothing where there are no FIFOs to open.
const openNonblock = 0
