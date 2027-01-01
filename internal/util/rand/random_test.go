// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rand_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/util/rand"
)

func TestRandomInt(t *testing.T) {
	t.Parallel()

	minVal := int64(1)
	maxVal := int64(10)
	seed := int64(12345)
	randomInt := rand.RandomInt(minVal, maxVal, seed)
	require.GreaterOrEqual(t, randomInt, minVal)
	require.LessOrEqual(t, randomInt, maxVal)
}

func TestRandomString(t *testing.T) {
	t.Parallel()
	seed := int64(12345)
	randomString := rand.RandomString(10, seed)
	require.NotEmpty(t, randomString)
	require.Len(t, randomString, 10)
}

func TestRandomName(t *testing.T) {
	t.Parallel()

	seed := int64(12345)
	name := rand.RandomName(seed)
	require.NotEmpty(t, name)
	require.Len(t, name, 10)
}

func TestRandomFrom(t *testing.T) {
	t.Parallel()

	seed := int64(12345)
	choices := []string{"a", "b", "c", "d", "e"}
	choice := rand.RandomFrom(choices, seed)
	require.NotEmpty(t, choice)
	require.Contains(t, choices, choice)
}

// Tests running in parallel often share one seed, so concurrent calls must not
// end up with the same source.
func TestNewRandUniqueWhenConcurrent(t *testing.T) {
	t.Parallel()

	const workers, calls = 16, 500
	got := make([][]string, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for range calls {
				got[w] = append(got[w], rand.RandomName(1))
			}
		})
	}
	wg.Wait()

	seen := make(map[string]struct{}, workers*calls)
	for _, names := range got {
		for _, name := range names {
			seen[name] = struct{}{}
		}
	}
	require.Zero(t, workers*calls-len(seen), "duplicate names from concurrent calls")
}
