//go:build !(dot && (donut || cannoli))

package speaker

// volumeInFront is off on this fork's Show, Dot and Spot (reverted), and on the panel, which has no
// tuning to put a volume in front of: the volume attenuates what the tuning produced.
const volumeInFront = false
