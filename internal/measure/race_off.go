// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !race

package measure

// RaceEnabled reports a binary built with -race, whose memory figures are
// several times the real ones.
const RaceEnabled = false
