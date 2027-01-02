// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import "time"

// SetHTTPClientTimeoutForTest overrides the HTTP client timeout used by the
// credential helpers and returns a function that restores the previous value.
func SetHTTPClientTimeoutForTest(d time.Duration) (restore func()) {
	old := httpClientTimeout
	httpClientTimeout = d
	return func() { httpClientTimeout = old }
}
