// Package e2e holds jboot's end-to-end tests. They install real
// packages and change $HOME, so they only build with the e2e tag and only run
// as root inside a throwaway container with JBOOT_E2E=1 and JBOOT_BIN set to
// a jboot binary. CI's e2e job runs them; see .github/workflows/ci.yml.
package e2e
