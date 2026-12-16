package contractreplay

import (
	"fmt"
	"sort"
)

// profileSpec is one closed replay profile: the transports and traces the
// harness can actually execute for it. The same table is consulted by manifest
// parsing and by RunCase, so a second registry cannot drift from this one.
type profileSpec struct {
	Transports []string
	Traces     []string
}

// closedProfiles is the complete set of replayable plugin assemblies. A
// manifest cannot name an assembly that does not appear here.
var closedProfiles = map[string]profileSpec{
	ProfileDecoder:    {Transports: []string{TransportDecoder}, Traces: []string{TraceNotApplicable}},
	ProfileOrder:      {Transports: []string{TransportMemory}, Traces: []string{TraceSDK}},
	ProfileAccept:     {Transports: []string{TransportMemory}, Traces: []string{TraceSDK}},
	ProfilePermission: {Transports: []string{TransportMemory}, Traces: []string{TraceSDK}},
	ProfileConfig:     {Transports: []string{TransportMemory}, Traces: []string{TraceSDK}},
	ProfileStore:      {Transports: []string{TransportMemory}, Traces: []string{TraceSDK}},
	ProfileError:      {Transports: []string{TransportMemory}, Traces: []string{TraceSDK}},
	ProfileWireError:  {Transports: []string{TransportWire}, Traces: []string{TraceSDK}},
	ProfileSystem:     {Transports: []string{TransportMemory, TransportWire}, Traces: []string{TraceNotApplicable}},
	ProfilePoke:       {Transports: []string{TransportMemory, TransportWire}, Traces: []string{TraceNotApplicable}},
	ProfileProduct:    {Transports: []string{TransportMemory, TransportWire}, Traces: []string{TraceNotApplicable}},
	ProfileYenai:      {Transports: []string{TransportMemory, TransportWire}, Traces: []string{TraceNotApplicable}},
}

// supportedProfileNames returns the closed registry in deterministic order for
// diagnostics.
func supportedProfileNames() []string {
	names := make([]string, 0, len(closedProfiles))
	for name := range closedProfiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// validateProfile checks the profile against the closed registry and rejects
// transport/trace pairs the harness does not implement.
func (c *Case) validateProfile(path string) error {
	if !validProfile(c.Profile) {
		return schemaError("schema.required", path+".profile", "profile must be 1..64 lowercase characters")
	}
	spec, ok := closedProfiles[c.Profile]
	if !ok {
		return schemaError("schema.profile_unknown", path+".profile",
			fmt.Sprintf("profile %q is outside the closed replay registry", c.Profile))
	}
	if !contains(spec.Transports, c.Transport) {
		return schemaError("schema.profile_transport", path+".transport",
			fmt.Sprintf("profile %q does not run on transport %q", c.Profile, c.Transport))
	}
	if !contains(spec.Traces, c.Trace) {
		return schemaError("schema.profile_trace", path+".trace",
			fmt.Sprintf("profile %q does not support trace %q", c.Profile, c.Trace))
	}
	return nil
}
