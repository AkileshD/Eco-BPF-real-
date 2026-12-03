// Package rapl provides EnergySource implementations and counter wraparound handling.
//
// Sources: Mock (any OS) and Sysfs (RAPL powercap package zones; Open uses it on Linux).
// Meter turns successive counter readings into checked watts.
package rapl
