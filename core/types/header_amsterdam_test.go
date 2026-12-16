package types

import (
	"encoding/json"
	"testing"

	"github.com/morph-l2/go-ethereum/common"
	"github.com/morph-l2/go-ethereum/rlp"
)

// Hoodi L1 block 4224601 (0x407659), after the Amsterdam fork.
const hoodiAmsterdamHeaderJSON = `{
  "baseFeePerGas": "0x35762d81",
  "blobGasUsed": "0x200000",
  "blockAccessListHash": "0xbdb7ca273c2e1687dcdc58857e43e9bbb3f131339db0a095069cde3176a1f88f",
  "difficulty": "0x0",
  "excessBlobGas": "0xc84d381",
  "extraData": "0x726275696c6465722e6d6967616c6162732e657468",
  "gasLimit": "0xbebc200",
  "gasUsed": "0xbeaa460",
  "hash": "0xf7ddda2f367a8000b5e61852efb12e8f8a51dabb046579cb3578112ab52e7256",
  "logsBloom": "0x20000200000000001000010040000000000000000000000000400000000000000000000000000000000000000004000000000000000000000000000000800004000000400000000000000008000000000000020000000000000000000000000000000000000000002000000000000000000000000000000000800010000000000000000000000000000000000000000000000000000000000000000000000020000010000000000000000000000000000000000000002000000000000000010010000002000000000008000000000000000000000000000000000000000000400000000000008000000000000000000000000000000000000000000000000000",
  "miner": "0xc4e4d47058471b307105451671afc559111ae204",
  "mixHash": "0x4c3a7991917444b91d5f18569353b41b938a8bd8f3b5e65d0a1574b2ca8b5e50",
  "nonce": "0x0000000000000000",
  "number": "0x407659",
  "parentBeaconBlockRoot": "0x728c9a2671c860ee0efd5762ae9870be73abc8a2a77016f09f972bf97512a8d3",
  "parentHash": "0xdfa842f7cda8cf73233632c39df9a6734680ef54fa8d5b68b15d49b674606dbd",
  "receiptsRoot": "0x2ed693e662ba44fa05b7a1034ddda29fc3bd620a358f8242310727acccf43512",
  "requestsHash": "0xe3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "sha3Uncles": "0x1dcc4de8dec75d7aab85b567b6ccd41ad312451b948a7413f0a142fd40d49347",
  "slotNumber": "0x46357f",
  "stateRoot": "0x26b08cf1c5c8af2c807df22f6b86c66d5ea1b49c76968fc7615c98d929d3286a",
  "timestamp": "0x6b22930c",
  "transactionsRoot": "0x17a7a3e2712c2d78b90204b19757aa46eb8ba53087a452476e5a31506c3a331f",
  "withdrawalsRoot": "0xc6cd44315169d99212228c8b471f0fbd7d6fc2400197292c337c2b4495c4791f"
}`

func TestAmsterdamHeaderHash(t *testing.T) {
	want := common.HexToHash("0xf7ddda2f367a8000b5e61852efb12e8f8a51dabb046579cb3578112ab52e7256")

	var h Header
	if err := json.Unmarshal([]byte(hoodiAmsterdamHeaderJSON), &h); err != nil {
		t.Fatal(err)
	}
	if h.BlockAccessListHash == nil || h.SlotNumber == nil {
		t.Fatal("Amsterdam header fields not decoded")
	}
	if got := h.Hash(); got != want {
		t.Fatalf("hash mismatch: got %s, want %s", got, want)
	}

	// The fields survive an RLP round trip.
	enc, err := rlp.EncodeToBytes(&h)
	if err != nil {
		t.Fatal(err)
	}
	var dec Header
	if err := rlp.DecodeBytes(enc, &dec); err != nil {
		t.Fatal(err)
	}
	if got := dec.Hash(); got != want {
		t.Fatalf("hash mismatch after RLP round trip: got %s, want %s", got, want)
	}

	// CopyHeader does not share the fields with the original.
	cpy := CopyHeader(&h)
	*cpy.BlockAccessListHash = common.Hash{}
	*cpy.SlotNumber = 0
	if got := h.Hash(); got != want {
		t.Fatalf("modifying a copy changed the original: got %s, want %s", got, want)
	}
}
