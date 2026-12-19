// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package diff provides the diff rule data ingest engine
package diff

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/proto"

	pbinternal "github.com/mindersec/minder/internal/proto"
)

func TestGoParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		description          string
		content              string
		expectedCount        int
		expectedDependencies []*pbinternal.Dependency
	}{
		{
			description: "Single addition",
			content: `
	github.com/openfga/go-sdk v0.3.4
+	github.com/openfga/openfga v1.4.3
	github.com/pkg/browser v0.0.0-20210911075715-681adbf594b8
	github.com/prometheus/client_golang v1.18.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "github.com/openfga/openfga",
					Version:   "v1.4.3",
				},
			},
		},
		{
			description: "Single removal",
			content: `
	gopkg.in/go-jose/go-jose.v2 v2.6.1 // indirect
-	gotest.tools/v3 v3.4.0 // indirect
	k8s.io/utils v0.0.0-20230726121419-3b25d923346b // indirect`,
			expectedCount:        0,
			expectedDependencies: nil,
		},
		{
			description: "Mixed additions and removals",
			content: `
+	go.opentelemetry.io/proto/otlp v1.0.0
+	go.uber.org/mock v0.4.0 // indirect
	golang.org/x/time v0.5.0 // indirect
	gopkg.in/go-jose/go-jose.v2 v2.6.1 // indirect
-	gotest.tools/v3 v3.4.0 // indirect
	k8s.io/utils v0.0.0-20230726121419-3b25d923346b // indirect`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "go.opentelemetry.io/proto/otlp",
					Version:   "v1.0.0",
				},
			},
		},
		{
			description: "Indirect addition",
			content: `
+	go.opentelemetry.io/proto/otlp v1.0.0 // indirect
+	go.uber.org/mock v0.4.0 // indirect
	golang.org/x/time v0.5.0 // indirect
	gopkg.in/go-jose/go-jose.v2 v2.6.1 // indirect
-	gotest.tools/v3 v3.4.0 // indirect
	k8s.io/utils v0.0.0-20230726121419-3b25d923346b // indirect`,
			expectedCount:        0,
			expectedDependencies: []*pbinternal.Dependency{},
		},
		{
			description: "Replace",
			content: `
	k8s.io/klog/v2 v2.110.1 // indirect
	sigs.k8s.io/yaml v1.4.0 // indirect
)
+
+replace github.com/opencontainers/runc => github.com/stacklok/runc v1.1.12`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "github.com/stacklok/runc",
					Version:   "v1.1.12",
				},
			},
		},
		{
			description: "Bad Replace",
			content: `
	k8s.io/klog/v2 v2.110.1 // indirect
	sigs.k8s.io/yaml v1.4.0 // indirect
)
+
+replace github.com/opencontainers/runc => `,
			expectedCount:        0,
			expectedDependencies: []*pbinternal.Dependency{},
		},
		{
			description: "Replace with versions on both sides",
			content: `
+replace github.com/a/b v1.0.0 => github.com/c/d v2.0.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "github.com/c/d",
					Version:   "v2.0.0",
				},
			},
		},
		{
			description: "Replace block reports the replacement",
			content: `
 replace (
+	github.com/old/lib v1.0.0 => github.com/new/lib v1.2.3
+	github.com/local/lib => ../local/lib
 )`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "github.com/new/lib",
					Version:   "v1.2.3",
				},
			},
		},
		{
			description: "Replace with a local directory",
			content: `
+replace github.com/x/y v1.0.0 => ./y`,
			expectedCount:        0,
			expectedDependencies: []*pbinternal.Dependency{},
		},
		{
			description: "Exclude and retract blocks are not dependencies",
			content: `
 exclude (
+	github.com/bad/mod v1.1.0
 )
+exclude github.com/bad/other v1.0.0
 retract (
+	v1.0.1 // published by mistake
+	[v1.2.0, v1.2.3]
 )`,
			expectedCount:        0,
			expectedDependencies: []*pbinternal.Dependency{},
		},
		{
			description: "Block state resets at a hunk header",
			content: `
 replace (
+	github.com/old/lib v1.0.0 => github.com/new/lib v1.2.3
@@ -40,3 +41,4 @@
+	github.com/openfga/openfga v1.4.3`,
			expectedCount: 2,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "github.com/new/lib",
					Version:   "v1.2.3",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "github.com/openfga/openfga",
					Version:   "v1.4.3",
				},
			},
		},
		{
			description: "Bad Require",
			content: `
	k8s.io/klog/v2 v2.110.1 // indirect
	sigs.k8s.io/yaml v1.4.0 // indirect
)
+
+require github.com/opencontainers/runc`,
			expectedCount:        0,
			expectedDependencies: []*pbinternal.Dependency{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			t.Parallel()
			got, err := goParse(tt.content)
			if err != nil {
				t.Fatalf("goParse() returned error: %v", err)
			}

			assert.Equal(t, tt.expectedCount, len(got), "mismatched dependency count")

			for i, expectedDep := range tt.expectedDependencies {
				if !proto.Equal(expectedDep, got[i]) {
					t.Errorf("mismatch at index %d: expected %v, got %v", i, expectedDep, got[i])
				}
			}
		})
	}
}

func TestPyPiParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		description          string
		content              string
		expectedCount        int
		expectedDependencies []*pbinternal.Dependency
	}{
		{
			description: "Single addition, exact version",
			content: `
 Flask
+requests==2.19.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
			},
		},
		{
			description: "Single addition, exact version, comment",
			content: `
 Flask
+# this version has a CVE
+requests==2.19.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
			},
		},
		{
			description: "Single addition, exact version, whitespace",
			content: `
 Flask
+ 
+requests==2.19.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
			},
		},
		{
			description: "Single addition, greater or equal version",
			content: `
 Flask
+requests>=2.19.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
			},
		},
		{
			description: "Single addition, greater or equal version",
			content: `
 Flask
+requests>=2.19.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
			},
		},
		{
			description: "Single addition, exact version, comment",
			content: `
 Flask
+requests==2.19.0 # this version has a CVE`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
			},
		},
		{
			description: "Single addition, wildcard version",
			content: `
 Flask
+requests==2.*`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2",
				},
			},
		},
		{
			description: "Single addition, no version",
			content: `
 Flask
+requests`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "",
				},
			},
		},
		{
			description: "Single addition, lower or equal version",
			content: `
 Flask
+requests<=2.19.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
			},
		},
		{
			description: "Single addition, version range",
			content: `
 Flask
+requests<3,>=2.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.0",
				},
			},
		},
		{
			description: "Single addition, version range reversed",
			content: `
 Flask
+requests>=2.0,<3`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.0",
				},
			},
		},
		{
			description: "Multiple additions",
			content: `
 Flask
+requests>=2.0,<3
+pandas<0.25.0,>=0.24.0
+numpy==1.16.0`,
			expectedCount: 3,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "pandas",
					Version:   "0.24.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "numpy",
					Version:   "1.16.0",
				},
			},
		},
		{
			description: "Extras are not part of the package name",
			content: `
+requests[security]==2.19.0
+Django[argon2,bcrypt]>=4.2,<5
+celery[redis]`,
			expectedCount: 3,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "Django",
					Version:   "4.2",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "celery",
					Version:   "",
				},
			},
		},
		{
			description: "Parentheses around the specifiers are not part of the package name",
			content: `
+requests (>=2.19.0)
+Django[argon2] (>=4.2,<5)`,
			expectedCount: 2,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.19.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "Django",
					Version:   "4.2",
				},
			},
		},
		{
			description: "Compatible release and arbitrary equality",
			content: `
+urllib3~=1.26.0
+flask ~= 2.0
+pyyaml===5.3`,
			expectedCount: 3,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "urllib3",
					Version:   "1.26.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "flask",
					Version:   "2.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "pyyaml",
					Version:   "5.3",
				},
			},
		},
		{
			description: "pip options are not requirements",
			content: `
+-r other.txt
+-e git+https://github.com/x/y.git#egg=y
+--hash=sha256:abc
+cryptography==41.0.0`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "cryptography",
					Version:   "41.0.0",
				},
			},
		},
		{
			description: "PEP 440 pre, post and development releases",
			content: `
+django==4.2rc1
+requests==2.31.0.post1
+flask==2.3.dev4
+Werkzeug==2.0.0RC1`,
			expectedCount: 4,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "django",
					Version:   "4.2rc1",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.31.0.post1",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "flask",
					Version:   "2.3.dev4",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "Werkzeug",
					Version:   "2.0.0RC1",
				},
			},
		},
		{
			description: "PEP 440 epochs and local versions",
			content: `
+pkg==1!2.0
+urllib3==2.0.0+local`,
			expectedCount: 2,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "pkg",
					Version:   "1!2.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "urllib3",
					Version:   "2.0.0+local",
				},
			},
		},
		{
			description: "A version ends at a word boundary, and may have a v prefix",
			content: `
+pkg===1.0-custom
+other==v1.0
+third==V2.3rc1`,
			expectedCount: 3,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "pkg",
					Version:   "1.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "other",
					Version:   "1.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "third",
					Version:   "2.3rc1",
				},
			},
		},
		{
			description: "Wildcards and environment markers are not part of the version",
			content: `
+six==1.2.*
+click>=8.0 ; python_version >= "3.7"`,
			expectedCount: 2,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "six",
					Version:   "1.2",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "click",
					Version:   "8.0",
				},
			},
		},
		{
			description: "No additions",
			content: `
 Flask
# just a comment
`,
			expectedCount:        0,
			expectedDependencies: []*pbinternal.Dependency{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			t.Parallel()
			got, err := requirementsParse(tt.content)
			if err != nil {
				t.Fatalf("goParse() returned error: %v", err)
			}

			assert.Equal(t, tt.expectedCount, len(got), "mismatched dependency count")

			for i, expectedDep := range tt.expectedDependencies {
				if !proto.Equal(expectedDep, got[i]) {
					t.Errorf("mismatch at index %d: expected %v, got %v", i, expectedDep, got[i])
				}
			}
		})
	}
}

func TestNpmParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		description          string
		content              string
		expectedCount        int
		expectedDependencies []*pbinternal.Dependency
	}{
		{
			description: "New dependency addition",
			content: `
       "version": "1.0.0",
       "license": "ISC",
       "dependencies": {
+        "chalk": "^5.3.0",
         "lodash": "^3.7.0"
       }
     },
+    "node_modules/chalk": {
+      "version": "5.3.0",
+      "resolved": "https://registry.npmjs.org/chalk/-/chalk-5.3.0.tgz",
+      "integrity": "sha512-dLitG79d+GV1Nb/VYcCDFivJeK1hiukt9QjRNVOsUtTy1rR1YJsmpGGTZ3qJos+uw7WmWF4wUwBd9jxjocFC2w==",
+      "engines": {
+        "node": "^12.17.0 || ^14.13 || >=16.0.0"
+      },
+      "funding": {
+        "url": "https://github.com/chalk/chalk?sponsor=1"
+      }
+    },
     "node_modules/lodash": {
       "version": "3.10.1",
       "resolved": "https://registry.npmjs.org/lodash/-/lodash-3.10.1.tgz",
`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "chalk",
					Version:   "5.3.0",
				},
			},
		},
		{
			description: "Exising dependency version update",
			content: `
       }
     },
     "node_modules/lodash": {
-      "version": "4.17.16",
-      "resolved": "https://registry.npmjs.org/lodash/-/lodash-4.17.16.tgz",
-      "integrity": "sha512-mzxOTaU4AsJhnIujhngm+OnA6JX4fTI8D5H26wwGd+BJ57bW70oyRwTqo6EFJm1jTZ7hCo7yVzH1vB8TMFd2ww=="
+      "version": "4.17.21",
+      "resolved": "https://registry.npmjs.org/lodash/-/lodash-4.17.21.tgz",
+      "integrity": "sha512-v2kDEe57lecTulaDIuNTPy3Ry4gLGJ6Z1O3vE1krgXZNrsQ+LFTGHVxVjcXPs17LhbZVGedAJv8XZ1tvj5FvSg=="
     }
   }
 }
`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "lodash",
					Version:   "4.17.21",
				},
			},
		},
		{
			description: "Entirely new package-lock.json",
			content: `
+{
+  "name": "public-repo",
+  "version": "1.0.0",
+  "lockfileVersion": 3,
+  "requires": true,
+  "packages": {
+    "": {
+      "name": "public-repo",
+      "version": "1.0.0",
+      "license": "ISC",
+      "dependencies": {
+        "lodash": "^4.17.21"
+      }
+    },
+    "node_modules/lodash": {
+      "version": "4.17.21",
+      "resolved": "https://registry.npmjs.org/lodash/-/lodash-4.17.21.tgz",
+      "integrity": "sha512-v2kDEe57lecTulaDIuNTPy3Ry4gLGJ6Z1O3vE1krgXZNrsQ+LFTGHVxVjcXPs17LhbZVGedAJv8XZ1tvj5FvSg=="
+    }
+  }
+}
`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "lodash",
					Version:   "4.17.21",
				},
			},
		},
		{
			description: "Multiple new dependencies",
			content: `
       "version": "1.0.0",
       "license": "ISC",
       "dependencies": {
+        "@types/node": "^20.9.0",
         "lodash": "^4.17.16"
       }
     },
+    "node_modules/@types/node": {
+      "version": "20.9.0",
+      "resolved": "https://registry.npmjs.org/@types/node/-/node-20.9.0.tgz",
+      "integrity": "sha512-nekiGu2NDb1BcVofVcEKMIwzlx4NjHlcjhoxxKBNLtz15Y1z7MYf549DFvkHSId02Ax6kGwWntIBPC3l/JZcmw==",
+      "dependencies": {
+        "undici-types": "~5.26.4"
+      }
+    },
     "node_modules/lodash": {
       "version": "4.17.16",
       "resolved": "https://registry.npmjs.org/lodash/-/lodash-4.17.16.tgz",
       "integrity": "sha512-mzxOTaU4AsJhnIujhngm+OnA6JX4fTI8D5H26wwGd+BJ57bW70oyRwTqo6EFJm1jTZ7hCo7yVzH1vB8TMFd2ww=="
+    },
+    "node_modules/undici-types": {
+      "version": "5.26.5",
+      "resolved": "https://registry.npmjs.org/undici-types/-/undici-types-5.26.5.tgz",
+      "integrity": "sha512-JlCMO+ehdEIKqlFxk6IfVoAUVmgz7cU7zD/h9XZ0qzeosSHmUJVOzSQvvYSYWXkFXC+IfLKSIffhv0sVZup6pA=="
     }
   }
 }
`,
			expectedCount: 2,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "@types/node",
					Version:   "20.9.0",
				},
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "undici-types",
					Version:   "5.26.5",
				},
			},
		},
		{
			description: "Aliased dependency reports the package it aliases",
			content: `
+    "node_modules/my-lodash": {
+      "name": "lodash",
+      "version": "4.17.20",
+      "resolved": "https://registry.npmjs.org/lodash/-/lodash-4.17.20.tgz",
+      "license": "MIT"
+    },
`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "lodash",
					Version:   "4.17.20",
				},
			},
		},
		{
			description: "Workspace packages are not dependencies",
			content: `
+    "packages/web": {
+      "name": "@acme/web",
+      "version": "0.1.0",
+      "dependencies": {
+        "lodash": "^4.17.21"
+      }
+    },
+    "node_modules/@acme/web": {
+      "resolved": "packages/web",
+      "link": true
+    },
`,
			expectedCount:        0,
			expectedDependencies: []*pbinternal.Dependency{},
		},
		{
			// A top-level workspace directory looks like a lockfile v1
			// dependency name, so it is still reported, but under its key: its
			// own "name" is not an alias.
			description: "Name of a workspace without a slash is not an alias",
			content: `
     "server": {
       "name": "@acme/server",
-      "version": "0.9.0",
+      "version": "2.0.0",
`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "server",
					Version:   "2.0.0",
				},
			},
		},
		{
			description: "Name of a nested object is not an alias",
			content: `
     "node_modules/chalk": {
+      "funding": {
+        "name": "sponsor"
+      },
+      "version": "5.3.0",
`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "chalk",
					Version:   "5.3.0",
				},
			},
		},
		{
			description: "Update whose removed lines open a block that a kept line closes",
			content: `
     "node_modules/webpack": {
-      "version": "4.46.0",
-      "dependencies": {
-        "acorn": "^6.4.1",
+      "version": "5.97.1",
+      "dependencies": {
+        "acorn": "^8.14.0",
         "chrome-trace-event": "^1.0.2",
`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "webpack",
					Version:   "5.97.1",
				},
			},
		},
		{
			description: "Update mixed with the removal of the next package",
			content: `
     "node_modules/webpack-sources": {
-      "version": "1.4.3",
-      "dependencies": {
-        "source-list-map": "^2.0.0"
-      }
-    },
-    "node_modules/xtend": {
-      "version": "4.0.2",
+      "version": "3.8.0",
       "engines": {
`,
			expectedCount: 1,
			expectedDependencies: []*pbinternal.Dependency{
				{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "webpack-sources",
					Version:   "3.8.0",
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			t.Parallel()
			got, err := npmParse(tt.content)
			if err != nil {
				t.Fatalf("goParse() returned error: %v", err)
			}

			assert.Equal(t, tt.expectedCount, len(got), "mismatched dependency count")

			for i, expectedDep := range tt.expectedDependencies {
				if !proto.Equal(expectedDep, got[i]) {
					t.Errorf("mismatch at index %d: expected %v, got %v", i, expectedDep, got[i])
				}
			}
		})
	}
}
