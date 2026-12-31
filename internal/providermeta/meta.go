// SPDX-License-Identifier: MPL-2.0

package providermeta

import (
	"github.com/port-experimental/port_labs_tf_provider/internal/client"
	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
)

// Meta is shared provider data for the feature/3.0.0 line.
type Meta struct {
	PortClient      *portclient.Client
	BlueprintClient *client.Client
}
