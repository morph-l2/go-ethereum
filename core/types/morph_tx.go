package types

import (
	"bytes"
	"errors"
	"io"
	"math/big"
	"strconv"

	"github.com/morph-l2/go-ethereum/common"
	"github.com/morph-l2/go-ethereum/rlp"
)

// Copyright 2021 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

// MorphTx version constants
const (
	// MorphTxVersion0 is the original format without Version, Reference, Memo fields
	MorphTxVersion0 = uint8(0)
	// MorphTxVersion1 includes Version, Reference, Memo fields
	MorphTxVersion1 = uint8(1)
	// MorphTxVersion2 extends version 1 with EIP-7702 authorizations
	MorphTxVersion2 = uint8(2)
)

// InferUnsignedMorphTxVersion resolves the version for an unsigned MorphTx:
//   - an explicit version is used as-is
//   - otherwise a non-empty authorization list selects v2
//   - otherwise MorphTx defaults to v1 (legacy v0 construction is folded into v1;
//     a nil or empty authorization list is treated as absent)
func InferUnsignedMorphTxVersion(explicit *uint8, authList []SetCodeAuthorization) uint8 {
	if explicit != nil {
		return *explicit
	}
	if len(authList) > 0 {
		return MorphTxVersion2
	}
	return MorphTxVersion1
}

type MorphTx struct {
	ChainID    *big.Int
	Nonce      uint64
	GasTipCap  *big.Int
	GasFeeCap  *big.Int
	Gas        uint64
	To         *common.Address `rlp:"nil"` // nil means contract creation
	Value      *big.Int
	Data       []byte
	AccessList AccessList

	Version    uint8                  // version of morph tx
	FeeTokenID uint16                 // ERC20 token ID for fee payment (0 = ETH)
	FeeLimit   *big.Int               // maximum fee in token units (optional)
	Reference  *common.Reference      // reference key for the transaction (optional, v1 only)
	Memo       *[]byte                // memo for the transaction (optional, v1 only)
	AuthList   []SetCodeAuthorization // EIP-7702 authorizations (v2 only)

	// Signature values
	V *big.Int `json:"v" gencodec:"required"`
	R *big.Int `json:"r" gencodec:"required"`
	S *big.Int `json:"s" gencodec:"required"`
}

// morphTxV0RLP is the RLP encoding structure for MorphTx version 0 (legacy format)
type v0MorphTxRLP struct {
	ChainID    *big.Int
	Nonce      uint64
	GasTipCap  *big.Int
	GasFeeCap  *big.Int
	Gas        uint64
	To         *common.Address `rlp:"nil"`
	Value      *big.Int
	Data       []byte
	AccessList AccessList
	FeeTokenID uint16
	FeeLimit   *big.Int
	V          *big.Int
	R          *big.Int
	S          *big.Int
}

// morphTxV1RLP is the RLP encoding structure for MorphTx version 1 (with Reference/Memo)
// Note: Version is NOT included here - it's encoded as a prefix byte before the RLP data
type v1MorphTxRLP struct {
	ChainID    *big.Int
	Nonce      uint64
	GasTipCap  *big.Int
	GasFeeCap  *big.Int
	Gas        uint64
	To         *common.Address `rlp:"nil"`
	Value      *big.Int
	Data       []byte
	AccessList AccessList
	FeeTokenID uint16
	FeeLimit   *big.Int
	Reference  []byte // Use []byte for RLP compatibility (common.Reference is [32]byte, can't decode empty)
	Memo       []byte // Use []byte for RLP compatibility
	V          *big.Int
	R          *big.Int
	S          *big.Int
}

// v2MorphTxRLP extends version 1 with EIP-7702 authorizations.
// Version is encoded as a prefix byte before the RLP data.
type v2MorphTxRLP struct {
	ChainID    *big.Int
	Nonce      uint64
	GasTipCap  *big.Int
	GasFeeCap  *big.Int
	Gas        uint64
	To         *common.Address `rlp:"nil"`
	Value      *big.Int
	Data       []byte
	AccessList AccessList
	FeeTokenID uint16
	FeeLimit   *big.Int
	Reference  []byte
	Memo       []byte
	AuthList   []SetCodeAuthorization
	V          *big.Int
	R          *big.Int
	S          *big.Int
}

// copy creates a deep copy of the transaction data and initializes all fields.
func (tx *MorphTx) copy() TxData {
	cpy := &MorphTx{
		Nonce:      tx.Nonce,
		Gas:        tx.Gas,
		To:         copyAddressPtr(tx.To),
		Data:       common.CopyBytes(tx.Data),
		FeeTokenID: tx.FeeTokenID,
		Version:    tx.Version,
		Reference:  copyReferencePtr(tx.Reference),
		Memo:       copyBytesPtr(tx.Memo),
		// These are copied below.
		AccessList: make(AccessList, len(tx.AccessList)),
		AuthList:   make([]SetCodeAuthorization, len(tx.AuthList)),
		Value:      new(big.Int),
		ChainID:    new(big.Int),
		GasTipCap:  new(big.Int),
		GasFeeCap:  new(big.Int),
		V:          new(big.Int),
		R:          new(big.Int),
		S:          new(big.Int),
	}
	copy(cpy.AccessList, tx.AccessList)
	copy(cpy.AuthList, tx.AuthList)
	if tx.Value != nil {
		cpy.Value.Set(tx.Value)
	}
	if tx.ChainID != nil {
		cpy.ChainID.Set(tx.ChainID)
	}
	if tx.GasTipCap != nil {
		cpy.GasTipCap.Set(tx.GasTipCap)
	}
	if tx.GasFeeCap != nil {
		cpy.GasFeeCap.Set(tx.GasFeeCap)
	}
	if tx.FeeLimit != nil {
		cpy.FeeLimit = new(big.Int).Set(tx.FeeLimit)
	}
	if tx.V != nil {
		cpy.V.Set(tx.V)
	}
	if tx.R != nil {
		cpy.R.Set(tx.R)
	}
	if tx.S != nil {
		cpy.S.Set(tx.S)
	}
	return cpy
}

// accessors for innerTx.
func (tx *MorphTx) txType() byte           { return MorphTxType }
func (tx *MorphTx) chainID() *big.Int      { return tx.ChainID }
func (tx *MorphTx) accessList() AccessList { return tx.AccessList }
func (tx *MorphTx) data() []byte           { return tx.Data }
func (tx *MorphTx) gas() uint64            { return tx.Gas }
func (tx *MorphTx) gasFeeCap() *big.Int    { return tx.GasFeeCap }
func (tx *MorphTx) gasTipCap() *big.Int    { return tx.GasTipCap }
func (tx *MorphTx) gasPrice() *big.Int     { return tx.GasFeeCap }
func (tx *MorphTx) value() *big.Int        { return tx.Value }
func (tx *MorphTx) nonce() uint64          { return tx.Nonce }
func (tx *MorphTx) to() *common.Address    { return tx.To }

func (tx *MorphTx) effectiveGasPrice(dst *big.Int, baseFee *big.Int) *big.Int {
	if baseFee == nil {
		return dst.Set(tx.GasFeeCap)
	}
	tip := dst.Sub(tx.GasFeeCap, baseFee)
	if tip.Cmp(tx.GasTipCap) > 0 {
		tip.Set(tx.GasTipCap)
	}
	return tip.Add(tip, baseFee)
}

func (tx *MorphTx) rawSignatureValues() (v, r, s *big.Int) {
	return tx.V, tx.R, tx.S
}

func (tx *MorphTx) setSignatureValues(chainID, v, r, s *big.Int) {
	tx.ChainID, tx.V, tx.R, tx.S = chainID, v, r, s
}

// EncodeRLP implements rlp.Encoder so that rlp.Encode produces the same output
// as the custom encode() method. Without this, Hash() falls back to reflection-based
// struct encoding which has different field order/count than the wire format.
func (tx *MorphTx) EncodeRLP(w io.Writer) error {
	buf := new(bytes.Buffer)
	if err := tx.encode(buf); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// DecodeRLP implements rlp.Decoder so that direct rlp.Decode calls use the
// version-aware decode logic instead of reflection-based struct decoding.
// Without this, the field order mismatch between MorphTx (which has Version
// before FeeTokenID) and the v0 wire format (which lacks Version) causes
// decode failures.
func (tx *MorphTx) DecodeRLP(s *rlp.Stream) error {
	kind, _, err := s.Kind()
	if err != nil {
		return err
	}
	if kind == rlp.List {
		// V0 format: data is a single RLP list
		raw, err := s.Raw()
		if err != nil {
			return err
		}
		return decodeV0MorphTxRLP(tx, raw)
	}
	// V1+ format: version byte followed by RLP list
	versionByte, err := s.Uint8()
	if err != nil {
		return err
	}
	if versionByte != MorphTxVersion1 && versionByte != MorphTxVersion2 {
		return errors.New("unsupported morph tx version: " + strconv.Itoa(int(versionByte)))
	}
	raw, err := s.Raw()
	if err != nil {
		return err
	}
	if versionByte == MorphTxVersion1 {
		return decodeV1MorphTxRLP(tx, raw)
	}
	return decodeV2MorphTxRLP(tx, raw)
}

func (tx *MorphTx) encode(b *bytes.Buffer) error {
	if tx.Version != MorphTxVersion2 && len(tx.AuthList) > 0 {
		return ErrMorphTxAuthListRequiresV2
	}
	switch tx.Version {
	case MorphTxVersion0:
		// Validate FeeTokenID for v0 (must match decodeV0MorphTxRLP behavior)
		if tx.FeeTokenID == 0 {
			return errors.New("invalid FeeTokenID for v0 morph tx")
		}
		// Encode as v0 format (legacy AltFeeTx compatible)
		// Format: RLP([chainID, nonce, ..., feeLimit, v, r, s])
		return rlp.Encode(b, &v0MorphTxRLP{
			ChainID:    tx.ChainID,
			Nonce:      tx.Nonce,
			GasTipCap:  tx.GasTipCap,
			GasFeeCap:  tx.GasFeeCap,
			Gas:        tx.Gas,
			To:         tx.To,
			Value:      tx.Value,
			Data:       tx.Data,
			AccessList: tx.AccessList,
			FeeTokenID: tx.FeeTokenID,
			FeeLimit:   tx.FeeLimit,
			V:          tx.V,
			R:          tx.R,
			S:          tx.S,
		})
	case MorphTxVersion1:
		// Encode as v1 format: [version byte] + RLP([...fields..., reference, memo])
		// Version is encoded as a prefix byte (similar to txType), not inside RLP
		b.WriteByte(tx.Version)
		// Convert pointer types to []byte for RLP encoding
		var reference []byte
		if tx.Reference != nil {
			reference = tx.Reference[:]
		}
		var memo []byte
		if tx.Memo != nil {
			memo = *tx.Memo
		}
		return rlp.Encode(b, &v1MorphTxRLP{
			ChainID:    tx.ChainID,
			Nonce:      tx.Nonce,
			GasTipCap:  tx.GasTipCap,
			GasFeeCap:  tx.GasFeeCap,
			Gas:        tx.Gas,
			To:         tx.To,
			Value:      tx.Value,
			Data:       tx.Data,
			AccessList: tx.AccessList,
			FeeTokenID: tx.FeeTokenID,
			FeeLimit:   tx.FeeLimit,
			Reference:  reference,
			Memo:       memo,
			V:          tx.V,
			R:          tx.R,
			S:          tx.S,
		})
	case MorphTxVersion2:
		b.WriteByte(tx.Version)
		var reference []byte
		if tx.Reference != nil {
			reference = tx.Reference[:]
		}
		var memo []byte
		if tx.Memo != nil {
			memo = *tx.Memo
		}
		return rlp.Encode(b, &v2MorphTxRLP{
			ChainID:    tx.ChainID,
			Nonce:      tx.Nonce,
			GasTipCap:  tx.GasTipCap,
			GasFeeCap:  tx.GasFeeCap,
			Gas:        tx.Gas,
			To:         tx.To,
			Value:      tx.Value,
			Data:       tx.Data,
			AccessList: tx.AccessList,
			FeeTokenID: tx.FeeTokenID,
			FeeLimit:   tx.FeeLimit,
			Reference:  reference,
			Memo:       memo,
			AuthList:   tx.AuthList,
			V:          tx.V,
			R:          tx.R,
			S:          tx.S,
		})
	default:
		return errors.New("unsupported morph tx version: " + strconv.Itoa(int(tx.Version)))
	}
}

func (tx *MorphTx) decode(input []byte) error {
	if len(input) == 0 {
		return errors.New("empty morph tx input")
	}

	// Check first byte to determine version:
	// - V0 format (legacy AltFeeTx): first byte is 0 or RLP list prefix (0xC0-0xFF)
	// - V1+ format: first byte is version (0x01, 0x02, ...) followed by RLP
	firstByte := input[0]
	if firstByte == 0 || firstByte >= 0xC0 {
		// V0 format: direct RLP decode (legacy compatible)
		return decodeV0MorphTxRLP(tx, input)
	}

	// V1+ format: first byte is version, rest is RLP
	if firstByte != MorphTxVersion1 && firstByte != MorphTxVersion2 {
		return errors.New("unsupported morph tx version: " + strconv.Itoa(int(firstByte)))
	}
	if firstByte == MorphTxVersion1 {
		return decodeV1MorphTxRLP(tx, input[1:])
	}
	return decodeV2MorphTxRLP(tx, input[1:])
}

func decodeV2MorphTxRLP(tx *MorphTx, blob []byte) error {
	var v2 v2MorphTxRLP
	if err := rlp.DecodeBytes(blob, &v2); err != nil {
		return err
	}
	if err := setVersionedMorphTxFields(tx, v2.ChainID, v2.Nonce, v2.GasTipCap, v2.GasFeeCap, v2.Gas, v2.To, v2.Value, v2.Data, v2.AccessList, v2.FeeTokenID, v2.FeeLimit, v2.Reference, v2.Memo, v2.V, v2.R, v2.S); err != nil {
		return err
	}
	tx.Version = MorphTxVersion2
	tx.AuthList = v2.AuthList
	return nil
}

func decodeV1MorphTxRLP(tx *MorphTx, blob []byte) error {
	var v1 v1MorphTxRLP
	if err := rlp.DecodeBytes(blob, &v1); err != nil {
		return err
	}
	if err := setVersionedMorphTxFields(tx, v1.ChainID, v1.Nonce, v1.GasTipCap, v1.GasFeeCap, v1.Gas, v1.To, v1.Value, v1.Data, v1.AccessList, v1.FeeTokenID, v1.FeeLimit, v1.Reference, v1.Memo, v1.V, v1.R, v1.S); err != nil {
		return err
	}
	tx.Version = MorphTxVersion1
	return nil
}

func setVersionedMorphTxFields(tx *MorphTx, chainID *big.Int, nonce uint64, gasTipCap, gasFeeCap *big.Int, gas uint64, to *common.Address, value *big.Int, data []byte, accessList AccessList, feeTokenID uint16, feeLimit *big.Int, reference, memo []byte, v, r, s *big.Int) error {
	tx.ChainID = chainID
	tx.Nonce = nonce
	tx.GasTipCap = gasTipCap
	tx.GasFeeCap = gasFeeCap
	tx.Gas = gas
	tx.To = to
	tx.Value = value
	tx.Data = data
	tx.AccessList = accessList
	if err := validateMorphTxFeeLimit(feeLimit); err != nil {
		return err
	}
	tx.FeeTokenID = feeTokenID
	tx.FeeLimit = feeLimit
	// Convert []byte to *common.Reference
	if len(reference) != 0 && len(reference) != common.ReferenceLength {
		return errors.New("invalid reference length: expected 0 or " + strconv.Itoa(common.ReferenceLength) + ", got " + strconv.Itoa(len(reference)))
	}
	if len(reference) == common.ReferenceLength {
		ref := common.BytesToReference(reference)
		tx.Reference = &ref
	}
	// Convert []byte to *[]byte and validate memo length
	if len(memo) > common.MaxMemoLength {
		return errors.New("memo exceeds maximum length of " + strconv.Itoa(common.MaxMemoLength) + " bytes, got " + strconv.Itoa(len(memo)))
	}
	if len(memo) > 0 {
		tx.Memo = &memo
	}
	tx.V = v
	tx.R = r
	tx.S = s
	return nil
}

func decodeV0MorphTxRLP(tx *MorphTx, blob []byte) error {
	var v0 v0MorphTxRLP
	if err := rlp.DecodeBytes(blob, &v0); err != nil {
		return err
	}

	if v0.FeeTokenID == 0 {
		return errors.New("invalid fee token id, expected non-zero")
	}
	if err := validateMorphTxFeeLimit(v0.FeeLimit); err != nil {
		return err
	}

	tx.ChainID = v0.ChainID
	tx.Nonce = v0.Nonce
	tx.GasTipCap = v0.GasTipCap
	tx.GasFeeCap = v0.GasFeeCap
	tx.Gas = v0.Gas
	tx.To = v0.To
	tx.Value = v0.Value
	tx.Data = v0.Data
	tx.AccessList = v0.AccessList
	tx.FeeTokenID = v0.FeeTokenID
	tx.FeeLimit = v0.FeeLimit
	tx.V = v0.V
	tx.R = v0.R
	tx.S = v0.S

	return nil
}

func (tx *MorphTx) sigHash(chainID *big.Int) common.Hash {
	switch tx.Version {
	case MorphTxVersion0:
		return tx.v0SigHash(chainID)
	case MorphTxVersion1:
		return tx.v1SigHash(chainID)
	default:
		// v0 and v1 are legacy payloads. Every later version, including v2,
		// uses the latest payload. Before v2 existed, every non-v0 version
		// used v1 the same way. The version byte is part of the payload, so
		// an unknown version does not produce a v2 signature. Encode, decode,
		// and ValidateMorphTxVersion still reject unknown versions.
		return tx.v2SigHash(chainID)
	}
}

func (tx *MorphTx) v2SigHash(chainID *big.Int) common.Hash {
	return prefixedRlpHash(
		MorphTxType,
		[]any{
			chainID,
			tx.Nonce,
			tx.GasTipCap,
			tx.GasFeeCap,
			tx.Gas,
			tx.To,
			tx.Value,
			tx.Data,
			tx.AccessList,
			tx.FeeTokenID,
			tx.FeeLimit,
			tx.Version,
			tx.Reference,
			tx.Memo,
			tx.AuthList,
		})
}

func (tx *MorphTx) v1SigHash(chainID *big.Int) common.Hash {
	return prefixedRlpHash(
		MorphTxType,
		[]any{
			chainID,
			tx.Nonce,
			tx.GasTipCap,
			tx.GasFeeCap,
			tx.Gas,
			tx.To,
			tx.Value,
			tx.Data,
			tx.AccessList,
			tx.FeeTokenID,
			tx.FeeLimit,
			tx.Version,
			tx.Reference,
			tx.Memo,
		})
}

func (tx *MorphTx) v0SigHash(chainID *big.Int) common.Hash {
	return prefixedRlpHash(
		MorphTxType,
		[]any{
			chainID,
			tx.Nonce,
			tx.GasTipCap,
			tx.GasFeeCap,
			tx.Gas,
			tx.To,
			tx.Value,
			tx.Data,
			tx.AccessList,
			tx.FeeTokenID,
			tx.FeeLimit,
		})
}
