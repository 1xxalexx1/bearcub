//go:build !race

package mdlite

// raceBuild is true under -race, where timing bounds do not apply.
const raceBuild = false
