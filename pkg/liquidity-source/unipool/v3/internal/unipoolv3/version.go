package unipoolv3

// ImplementationCodehash is extcodehash of the pair implementation this package ports. A tracker hands a state to
// this package only when the pair's beacon serves code with this hash: any other implementation is a new version of
// the package, never simulated with this one.
const ImplementationCodehash = "0x15f0acbc792adcec1294460eab08750272d9f28be99cd102293eb975b5a75957"

// ProxyCodehash is extcodehash of a pair's own code, the beacon proxy the factory deploys, which runs the code its beacon
// serves. A tracker hands a state to this package only for a pair with this code.
const ProxyCodehash = "0x9d04950d274719d6657428f13a4015a3764c70a3e8e3848fdde4c38182d445d2"
