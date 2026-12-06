// Package qemutest holds tests that run against the Linux, FreeBSD and OpenBSD kernels' serial
// drivers in a QEMU VM, through qemu-test. They are behind the qemu build tag; run-qemu-tests.sh runs each
// scenario with the devices it needs and sets SERIAL_QEMU_SCENARIO, which the tests check before
// running.
package qemutest
