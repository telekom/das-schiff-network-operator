package neighborsync

import (
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"

	"github.com/cilium/ebpf/ringbuf"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/vishvananda/netlink"
	"go.uber.org/mock/gomock"
	"golang.org/x/sys/unix"

	mock_nl "github.com/telekom/das-schiff-network-operator/pkg/nl/mock"
)

var (
	mockCtrl  *gomock.Controller
	mockNlOps *mock_nl.MockToolkitInterface
)

func TestNeighborSync(t *testing.T) {
	RegisterFailHandler(Fail)
	mockCtrl = gomock.NewController(t)
	defer mockCtrl.Finish()
	RunSpecs(t, "NeighborSync Suite")
}

var _ = BeforeSuite(func() {
	mockNlOps = mock_nl.NewMockToolkitInterface(mockCtrl)
})

func noopSendNeighborRequest(_ int, _ net.HardwareAddr, _ netip.Addr) {}
func noopSendGratuitous(_ int, _ netip.Addr, _ net.HardwareAddr)      {}

var _ = Describe("neighSubscribeFn DI hook", func() {
	var ns *NeighborSync
	var subscribeCalled bool

	BeforeEach(func() {
		subscribeCalled = false
		ns = &NeighborSync{
			nlOps:                    mockNlOps,
			sendNeighborRequestFn:    noopSendNeighborRequest,
			sendGratuitousNeighborFn: noopSendGratuitous,
		}
	})

	It("calls neighSubscribeFn with ListExisting=true and correct channel directions", func() {
		ns.neighSubscribeFn = func(_ chan<- netlink.NeighUpdate, _ <-chan struct{}, opts netlink.NeighSubscribeOptions) error {
			subscribeCalled = true
			Expect(opts.ListExisting).To(BeTrue())
			// Return an error to stop the receiveUpdates loop after verifying options.
			return errors.New("stop")
		}

		done := make(chan struct{})
		go func() {
			ns.receiveUpdates()
			close(done)
		}()

		Eventually(func() bool { return subscribeCalled }, "2s").Should(BeTrue())
		Eventually(done, "2s").Should(BeClosed())
	})

	It("stops receiveUpdates loop when neighSubscribeFn returns an error", func() {
		callCount := 0
		ns.neighSubscribeFn = func(_ chan<- netlink.NeighUpdate, _ <-chan struct{}, _ netlink.NeighSubscribeOptions) error {
			callCount++
			return errors.New("subscribe failed")
		}

		done := make(chan struct{})
		go func() {
			ns.receiveUpdates()
			close(done)
		}()

		Eventually(done, "2s").Should(BeClosed())
		Expect(callCount).To(Equal(1))
	})
})

var _ = Describe("newRingbufReaderFn DI hook", func() {
	var ns *NeighborSync

	BeforeEach(func() {
		ns = &NeighborSync{
			nlOps:                    mockNlOps,
			sendNeighborRequestFn:    noopSendNeighborRequest,
			sendGratuitousNeighborFn: noopSendGratuitous,
		}
	})

	It("calls newRingbufReaderFn and exits runBpfNeighborSync when it returns an error", func() {
		ringbufCalled := false
		ns.newRingbufReaderFn = func() (*ringbuf.Reader, error) {
			ringbufCalled = true
			return nil, errors.New("ringbuf open failed")
		}

		done := make(chan struct{})
		go func() {
			ns.runBpfNeighborSync()
			close(done)
		}()

		Eventually(done, "2s").Should(BeClosed())
		Expect(ringbufCalled).To(BeTrue())
	})
})

var _ = Describe("EnsureNeighborSuppression", func() {
	var ns *NeighborSync
	var bpfAttachCallCount int
	var fakeLink netlink.Link

	BeforeEach(func() {
		bpfAttachCallCount = 0
		fakeLink = &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Index: 10, MasterIndex: 20}}

		ns = &NeighborSync{
			nlOps:                    mockNlOps,
			sendNeighborRequestFn:    noopSendNeighborRequest,
			sendGratuitousNeighborFn: noopSendGratuitous,
			bpfAttachFn: func(_ netlink.Link) error {
				bpfAttachCallCount++
				return nil
			},
			bpfDetachFn: func(_ netlink.Link) error { return nil },
		}
		ns.initOnce = sync.Once{}
	})

	It("calls bpfAttachFn once on first call", func() {
		mockNlOps.EXPECT().LinkByIndex(10).Return(fakeLink, nil).Times(1)
		mockNlOps.EXPECT().NeighList(20, gomock.Any()).Return(nil, nil).AnyTimes()

		err := ns.EnsureNeighborSuppression(20, 10)
		Expect(err).ToNot(HaveOccurred())
		Expect(bpfAttachCallCount).To(Equal(1))
	})

	It("is idempotent: second call with same vethID skips bpfAttachFn", func() {
		mockNlOps.EXPECT().LinkByIndex(10).Return(fakeLink, nil).Times(1)
		mockNlOps.EXPECT().NeighList(20, gomock.Any()).Return(nil, nil).AnyTimes()

		Expect(ns.EnsureNeighborSuppression(20, 10)).To(Succeed())
		Expect(ns.EnsureNeighborSuppression(20, 10)).To(Succeed())

		Expect(bpfAttachCallCount).To(Equal(1))
	})

	It("returns error when LinkByIndex fails", func() {
		mockNlOps.EXPECT().LinkByIndex(10).Return(nil, errors.New("link not found")).Times(1)

		err := ns.EnsureNeighborSuppression(20, 10)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to get link by index"))
	})

	It("returns error when bpfAttachFn fails", func() {
		ns.bpfAttachFn = func(_ netlink.Link) error {
			return errors.New("bpf attach failed")
		}
		mockNlOps.EXPECT().LinkByIndex(10).Return(fakeLink, nil).Times(1)

		err := ns.EnsureNeighborSuppression(20, 10)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to attach BPF program"))
	})

	It("does not add vethID to tracked maps when bpfAttachFn fails", func() {
		ns.bpfAttachFn = func(_ netlink.Link) error {
			return errors.New("bpf attach failed")
		}
		mockNlOps.EXPECT().LinkByIndex(10).Return(fakeLink, nil).Times(1)

		_ = ns.EnsureNeighborSuppression(20, 10)

		_, tracked := ns.receiveNeighbors.Load(10)
		Expect(tracked).To(BeFalse())
		_, gratuitous := ns.sendGratuitousNeighbor.Load(20)
		Expect(gratuitous).To(BeFalse())
	})
})

var _ = Describe("DisableNeighborSuppression", func() {
	var ns *NeighborSync
	var fakeLink netlink.Link

	BeforeEach(func() {
		fakeLink = &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Index: 10, MasterIndex: 20}}

		ns = &NeighborSync{
			nlOps:                    mockNlOps,
			sendNeighborRequestFn:    noopSendNeighborRequest,
			sendGratuitousNeighborFn: noopSendGratuitous,
			bpfAttachFn:              func(_ netlink.Link) error { return nil },
			bpfDetachFn:              func(_ netlink.Link) error { return nil },
		}
		ns.initOnce = sync.Once{}
	})

	It("clears in-memory maps on success", func() {
		mockNlOps.EXPECT().LinkByIndex(10).Return(fakeLink, nil).Times(1)
		ns.sendGratuitousNeighbor.Store(20, struct{}{})
		ns.receiveNeighbors.Store(10, struct{}{})

		err := ns.DisableNeighborSuppression(20, 10)
		Expect(err).ToNot(HaveOccurred())

		_, tracked := ns.receiveNeighbors.Load(10)
		Expect(tracked).To(BeFalse())
		_, gratuitous := ns.sendGratuitousNeighbor.Load(20)
		Expect(gratuitous).To(BeFalse())
	})

	It("returns error when LinkByIndex fails with a non-not-found error", func() {
		mockNlOps.EXPECT().LinkByIndex(10).Return(nil, errors.New("netlink io error")).Times(1)
		ns.sendGratuitousNeighbor.Store(20, struct{}{})
		ns.receiveNeighbors.Store(10, struct{}{})

		err := ns.DisableNeighborSuppression(20, 10)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to get link by index"))

		_, tracked := ns.receiveNeighbors.Load(10)
		Expect(tracked).To(BeTrue())
	})

	It("treats LinkByIndex link-not-found as benign and clears in-memory maps", func() {
		mockNlOps.EXPECT().LinkByIndex(10).Return(nil, netlink.LinkNotFoundError{}).Times(1)
		ns.sendGratuitousNeighbor.Store(20, struct{}{})
		ns.receiveNeighbors.Store(10, struct{}{})

		err := ns.DisableNeighborSuppression(20, 10)
		Expect(err).ToNot(HaveOccurred())

		_, tracked := ns.receiveNeighbors.Load(10)
		Expect(tracked).To(BeFalse())
		_, gratuitous := ns.sendGratuitousNeighbor.Load(20)
		Expect(gratuitous).To(BeFalse())
	})

	It("returns error when bpfDetachFn fails with non-not-found error", func() {
		ns.bpfDetachFn = func(_ netlink.Link) error {
			return errors.New("bpf detach failed")
		}
		mockNlOps.EXPECT().LinkByIndex(10).Return(fakeLink, nil).Times(1)
		ns.sendGratuitousNeighbor.Store(20, struct{}{})
		ns.receiveNeighbors.Store(10, struct{}{})

		err := ns.DisableNeighborSuppression(20, 10)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("failed to detach BPF program"))

		_, tracked := ns.receiveNeighbors.Load(10)
		Expect(tracked).To(BeTrue())
	})
})

var _ = Describe("replaceNeighborReachable with gratuitous ARP rejected", func() {
	var ns *NeighborSync
	// Own controller: the shared mock keeps AnyTimes expectations from other specs.
	var ctrl *gomock.Controller
	var nlOps *mock_nl.MockToolkitInterface
	vlan := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Index: 10, MasterIndex: 20}}
	ip := net.ParseIP("10.250.1.201").To4()
	mac := [6]byte{0xd6, 0xe1, 0xa7, 0x9d, 0x69, 0x8f}

	BeforeEach(func() {
		ctrl = gomock.NewController(GinkgoT())
		nlOps = mock_nl.NewMockToolkitInterface(ctrl)
		ns = &NeighborSync{
			nlOps:                    nlOps,
			sendNeighborRequestFn:    noopSendNeighborRequest,
			sendGratuitousNeighborFn: noopSendGratuitous,
		}
		ns.sendGratuitousNeighbor.Store(20, struct{}{})
		ns.SetAcceptGratuitousARP(20, false)
		nlOps.EXPECT().LinkByIndex(10).Return(vlan, nil)
	})

	AfterEach(func() { ctrl.Finish() })

	It("does not create an entry from gratuitous ARP", func() {
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return(nil, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).Times(0)
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, true)).To(Succeed())
	})

	It("updates an existing entry from gratuitous ARP as STALE", func() {
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return([]netlink.Neigh{{IP: ip}}, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).DoAndReturn(func(n *netlink.Neigh) error {
			Expect(n.State).To(Equal(netlink.NUD_STALE))
			return nil
		})
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, true)).To(Succeed())
	})

	It("does not replace a PERMANENT neighbor from gratuitous ARP", func() {
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return([]netlink.Neigh{{IP: ip, State: netlink.NUD_PERMANENT}}, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).Times(0)
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, true)).To(Succeed())
	})

	It("does not replace a NOARP neighbor from gratuitous ARP", func() {
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return([]netlink.Neigh{{IP: ip, State: netlink.NUD_NOARP}}, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).Times(0)
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, true)).To(Succeed())
	})

	It("drops gratuitous ARP when the neighbor list fails, even with a partial result", func() {
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return([]netlink.Neigh{{IP: ip}}, errors.New("netlink io error"))
		nlOps.EXPECT().NeighSet(gomock.Any()).Times(0)
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, true)).To(Succeed())
	})

	It("creates a REACHABLE entry from an ARP reply", func() {
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return(nil, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).DoAndReturn(func(n *netlink.Neigh) error {
			Expect(n.State).To(Equal(netlink.NUD_REACHABLE))
			return nil
		})
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, false)).To(Succeed())
	})

	It("creates an entry from gratuitous ARP once the network accepts", func() {
		ns.SetAcceptGratuitousARP(20, true)
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return(nil, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).Return(nil)
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, true)).To(Succeed())
	})

	It("does not broadcast a changed MAC from gratuitous ARP on a rejecting bridge", func() {
		sent := 0
		ns.sendGratuitousNeighborFn = func(_ int, _ netip.Addr, _ net.HardwareAddr) { sent++ }
		oldMAC := [6]byte{0x02, 0, 0, 0, 0, 1}
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return([]netlink.Neigh{{IP: ip, HardwareAddr: net.HardwareAddr(oldMAC[:])}}, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).DoAndReturn(func(n *netlink.Neigh) error {
			Expect(n.State).To(Equal(netlink.NUD_STALE))
			return nil
		})
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, true)).To(Succeed())
		Expect(sent).To(Equal(0))
	})

	It("broadcasts a changed MAC from an ordinary ARP reply on a rejecting bridge", func() {
		sent := 0
		ns.sendGratuitousNeighborFn = func(_ int, _ netip.Addr, _ net.HardwareAddr) { sent++ }
		oldMAC := [6]byte{0x02, 0, 0, 0, 0, 1}
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return([]netlink.Neigh{{IP: ip, HardwareAddr: net.HardwareAddr(oldMAC[:])}}, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).Return(nil)
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, false)).To(Succeed())
		Expect(sent).To(Equal(1))
	})

	It("broadcasts a changed MAC from gratuitous ARP on an accepting bridge", func() {
		sent := 0
		ns.sendGratuitousNeighborFn = func(_ int, _ netip.Addr, _ net.HardwareAddr) { sent++ }
		ns.SetAcceptGratuitousARP(20, true)
		oldMAC := [6]byte{0x02, 0, 0, 0, 0, 1}
		nlOps.EXPECT().NeighList(20, unix.AF_INET).Return([]netlink.Neigh{{IP: ip, HardwareAddr: net.HardwareAddr(oldMAC[:])}}, nil)
		nlOps.EXPECT().NeighSet(gomock.Any()).Return(nil)
		Expect(ns.replaceNeighborReachable(10, unix.AF_INET, ip, mac, true)).To(Succeed())
		Expect(sent).To(Equal(1))
	})
})
