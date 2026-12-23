// Package platform abstracts native desktop input and clipboard access.
package platform

import "omnikvm/internal/wire"

type Capture func(e wire.Event) bool // true swallows native event
