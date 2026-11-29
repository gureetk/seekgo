// SPDX-License-Identifier: AGPL-3.0-or-later

package engine

import "testing"

func TestQuery(t *testing.T) {
	if (Query{}).PageNumber() != 1 || (Query{Page: -3}).PageNumber() != 1 || (Query{Page: 4}).PageNumber() != 4 {
		t.Error("PageNumber")
	}
	if (Query{}).IsImages() || !(Query{Category: Images}).IsImages() {
		t.Error("IsImages")
	}
}
