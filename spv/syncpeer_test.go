package spv

import (
	"container/list"
	"net"
	"testing"
	"time"

	"github.com/ltcsuite/ltcd/chaincfg"
	"github.com/ltcsuite/ltcd/chaincfg/chainhash"
	"github.com/ltcsuite/ltcd/peer"
	"github.com/ltcsuite/ltcd/wire"
	"github.com/stretchr/testify/require"
)

// connectTestPeer returns a ServerPeer that has finished the version handshake
// with a remote peer at the given height over a loopback connection, and a
// channel that receives the getheaders messages the remote peer is sent.
func connectTestPeer(t *testing.T, height int32) (*ServerPeer,
	<-chan *wire.MsgGetHeaders) {

	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	getHeaders := make(chan *wire.MsgGetHeaders, 1)
	remote := peer.NewInboundPeer(&peer.Config{
		ChainParams:    &chaincfg.SimNetParams,
		AllowSelfConns: true,
		Services:       wire.SFNodeNetwork,
		NewestBlock: func() (*chainhash.Hash, int32, error) {
			return &chainhash.Hash{}, height, nil
		},
		Listeners: peer.MessageListeners{
			OnGetHeaders: func(_ *peer.Peer,
				msg *wire.MsgGetHeaders) {

				getHeaders <- msg
			},
		},
	})

	verack := make(chan struct{})
	local, err := peer.NewOutboundPeer(&peer.Config{
		ChainParams:    &chaincfg.SimNetParams,
		AllowSelfConns: true,
		Listeners: peer.MessageListeners{
			OnVerAck: func(*peer.Peer, *wire.MsgVerAck) {
				close(verack)
			},
		},
	}, listener.Addr().String())
	require.NoError(t, err)

	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	local.AssociateConnection(conn)
	remote.AssociateConnection(<-accepted)
	t.Cleanup(func() {
		local.Disconnect()
		remote.Disconnect()
	})

	select {
	case <-verack:
	case <-time.After(5 * time.Second):
		t.Fatal("handshake timed out")
	}

	return &ServerPeer{Peer: local}, getHeaders
}

// TestDeadPeerNotSyncPeer checks that a peer whose disconnect was handled
// before its new peer message is not made the sync peer. Nothing would reset
// it, so header sync would stop for good.
func TestDeadPeerNotSyncPeer(t *testing.T) {
	t.Parallel()

	bm, _, _, err := setupBlockManager(t)
	require.NoError(t, err)

	// The peer disconnects right after the handshake and its done peer
	// message reaches the block manager first.
	peers := list.New()
	dead, _ := connectTestPeer(t, 100)
	dead.Disconnect()
	dead.WaitForDisconnect()
	bm.handleDonePeerMsg(peers, dead)
	bm.handleNewPeerMsg(peers, dead)
	require.Nil(t, bm.SyncPeer())

	// A live peer that connects next becomes the sync peer and is asked
	// for headers.
	live, getHeaders := connectTestPeer(t, 100)
	bm.handleNewPeerMsg(peers, live)
	require.Equal(t, live, bm.SyncPeer())

	select {
	case <-getHeaders:
	case <-time.After(5 * time.Second):
		t.Fatal("live peer was not asked for headers")
	}
}
