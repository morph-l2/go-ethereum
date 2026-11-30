// Copyright 2014 The go-ethereum Authors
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

package types

import (
	"bytes"
	"container/heap"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sync/atomic"
	"time"

	"github.com/morph-l2/go-ethereum/common"
	"github.com/morph-l2/go-ethereum/common/math"
	"github.com/morph-l2/go-ethereum/crypto"
	"github.com/morph-l2/go-ethereum/rlp"
)

var (
	ErrInvalidSig                  = errors.New("invalid transaction v, r, s values")
	ErrUnexpectedProtection        = errors.New("transaction type does not supported EIP-155 protected signatures")
	ErrInvalidTxType               = errors.New("transaction type not valid in this context")
	ErrCostNotSupported            = errors.New("cost function morph transaction not support or use gasFee()")
	ErrTxTypeNotSupported          = errors.New("transaction type not supported")
	ErrGasFeeCapTooLow             = errors.New("fee cap less than base fee")
	ErrMemoTooLong                 = errors.New("memo exceeds maximum length of 64 bytes")
	ErrMorphTxV0IllegalExtraParams = errors.New("illegal extra parameters of version 0 MorphTx")
	// ErrMorphTxIllegalExtraParams is returned when feeLimit is set while paying
	// gas in ETH (feeTokenID == 0). The rule is independent of MorphTx version.
	ErrMorphTxIllegalExtraParams = errors.New("illegal extra parameters of MorphTx")
	// ErrMorphTxFeeLimitVeryHigh is returned when feeLimit does not fit in 256
	// bits. Other clients store the field as a uint256 and cannot decode more.
	ErrMorphTxFeeLimitVeryHigh   = errors.New("MorphTx fee limit higher than 2^256-1")
	ErrMorphTxV2ContractCreation = errors.New("MorphTx with an authorization list cannot create a contract")
	ErrMorphTxUnsupportedVersion = errors.New("unsupported MorphTx version")
	ErrMorphTxV1NotYetActive     = errors.New("MorphTx version 1 is not yet active (jade fork not reached)")
	ErrMorphTxV2NotYetActive     = errors.New("MorphTx version 2 is not yet active")
	ErrMorphTxAuthListRequiresV2 = errors.New("authorizationList is only valid on MorphTx version 2")
	errEmptyTypedTx              = errors.New("empty typed transaction bytes")
	errShortTypedTx              = errors.New("typed transaction too short")
	errInvalidYParity            = errors.New("'yParity' field must be 0 or 1")
	errVYParityMismatch          = errors.New("'v' and 'yParity' fields do not match")
	errVYParityMissing           = errors.New("missing 'yParity' or 'v' field in transaction")
)

// Transaction types.
const (
	LegacyTxType     = 0x00
	AccessListTxType = 0x01
	DynamicFeeTxType = 0x02
	BlobTxType       = 0x03
	SetCodeTxType    = 0x04

	L1MessageTxType = 0x7E
	MorphTxType     = 0x7F
)

// Transaction is an Ethereum transaction.
type Transaction struct {
	inner TxData    // Consensus contents of a transaction
	time  time.Time // Time first seen locally (spam avoidance)

	// caches
	hash atomic.Pointer[common.Hash]
	size atomic.Pointer[common.StorageSize]
	from atomic.Pointer[sigCache]
}

// NewTx creates a new transaction.
func NewTx(inner TxData) *Transaction {
	tx := new(Transaction)
	tx.setDecoded(inner.copy(), 0)
	return tx
}

// TxData is the underlying data of a transaction.
//
// This is implemented by DynamicFeeTx, LegacyTx and AccessListTx.
type TxData interface {
	txType() byte // returns the type ID
	copy() TxData // creates a deep copy and initializes all fields

	chainID() *big.Int
	accessList() AccessList
	data() []byte
	gas() uint64
	gasPrice() *big.Int
	gasTipCap() *big.Int
	gasFeeCap() *big.Int
	value() *big.Int
	nonce() uint64
	to() *common.Address

	rawSignatureValues() (v, r, s *big.Int)
	setSignatureValues(chainID, v, r, s *big.Int)

	// effectiveGasPrice computes the gas price paid by the transaction, given
	// the inclusion block baseFee.
	//
	// Unlike other TxData methods, the returned *big.Int should be an independent
	// copy of the computed value, i.e. callers are allowed to mutate the result.
	// Method implementations can use 'dst' to store the result.
	effectiveGasPrice(dst *big.Int, baseFee *big.Int) *big.Int

	encode(*bytes.Buffer) error
	decode([]byte) error

	// sigHash returns the hash of the transaction that is ought to be signed
	sigHash(*big.Int) common.Hash
}

// EncodeRLP implements rlp.Encoder
func (tx *Transaction) EncodeRLP(w io.Writer) error {
	if tx.Type() == LegacyTxType {
		return rlp.Encode(w, tx.inner)
	}
	// It's an EIP-2718 typed TX envelope.
	buf := encodeBufferPool.Get().(*bytes.Buffer)
	defer encodeBufferPool.Put(buf)
	buf.Reset()
	if err := tx.encodeTyped(buf); err != nil {
		return err
	}
	return rlp.Encode(w, buf.Bytes())
}

// encodeTyped writes the canonical encoding of a typed transaction to w.
func (tx *Transaction) encodeTyped(w *bytes.Buffer) error {
	w.WriteByte(tx.Type())
	return tx.inner.encode(w)
}

// MarshalBinary returns the canonical encoding of the transaction.
// For legacy transactions, it returns the RLP encoding. For EIP-2718 typed
// transactions, it returns the type and payload.
func (tx *Transaction) MarshalBinary() ([]byte, error) {
	if tx.Type() == LegacyTxType {
		return rlp.EncodeToBytes(tx.inner)
	}
	var buf bytes.Buffer
	err := tx.encodeTyped(&buf)
	return buf.Bytes(), err
}

// DecodeRLP implements rlp.Decoder
func (tx *Transaction) DecodeRLP(s *rlp.Stream) error {
	kind, size, err := s.Kind()
	switch {
	case err != nil:
		return err
	case kind == rlp.List:
		// It's a legacy transaction.
		var inner LegacyTx
		err := s.Decode(&inner)
		if err == nil {
			tx.setDecoded(&inner, int(rlp.ListSize(size)))
		}
		return err
	case kind == rlp.Byte:
		return errShortTypedTx
	default:
		// It's an EIP-2718 typed TX envelope.
		// First read the tx payload bytes into a temporary buffer.
		b, buf, err := getPooledBuffer(size)
		if err != nil {
			return err
		}
		defer encodeBufferPool.Put(buf)
		if err := s.ReadBytes(b); err != nil {
			return err
		}
		// Now decode the inner transaction.
		inner, err := tx.decodeTyped(b)
		if err == nil {
			tx.setDecoded(inner, int(size))
		}
		return err
	}
}

// UnmarshalBinary decodes the canonical encoding of transactions.
// It supports legacy RLP transactions and EIP2718 typed transactions.
func (tx *Transaction) UnmarshalBinary(b []byte) error {
	if len(b) > 0 && b[0] > 0x7f {
		// It's a legacy transaction.
		var data LegacyTx
		err := rlp.DecodeBytes(b, &data)
		if err != nil {
			return err
		}
		tx.setDecoded(&data, len(b))
		return nil
	}
	// It's an EIP2718 typed transaction envelope.
	inner, err := tx.decodeTyped(b)
	if err != nil {
		return err
	}
	tx.setDecoded(inner, len(b))
	return nil
}

// decodeTyped decodes a typed transaction from the canonical format.
func (tx *Transaction) decodeTyped(b []byte) (TxData, error) {
	if len(b) <= 1 {
		return nil, errShortTypedTx
	}
	var inner TxData
	switch b[0] {
	case AccessListTxType:
		inner = new(AccessListTx)
	case DynamicFeeTxType:
		inner = new(DynamicFeeTx)
	case BlobTxType:
		inner = new(BlobTx)
	case L1MessageTxType:
		inner = new(L1MessageTx)
	case SetCodeTxType:
		inner = new(SetCodeTx)
	case MorphTxType:
		inner = new(MorphTx)
	default:
		return nil, ErrTxTypeNotSupported
	}
	err := inner.decode(b[1:])
	return inner, err
}

// setDecoded sets the inner transaction and size after decoding.
func (tx *Transaction) setDecoded(inner TxData, size int) {
	tx.inner = inner
	tx.time = time.Now()
	if size > 0 {
		newsize := common.StorageSize(size)
		tx.size.Store(&newsize)
	}
}

func sanityCheckSignature(v *big.Int, r *big.Int, s *big.Int, maybeProtected bool) error {
	if isProtectedV(v) && !maybeProtected {
		return ErrUnexpectedProtection
	}

	var plainV byte
	if isProtectedV(v) {
		chainID := deriveChainId(v).Uint64()
		plainV = byte(v.Uint64() - 35 - 2*chainID)
	} else if maybeProtected {
		// Only EIP-155 signatures can be optionally protected. Since
		// we determined this v value is not protected, it must be a
		// raw 27 or 28.
		plainV = byte(v.Uint64() - 27)
	} else {
		// If the signature is not optionally protected, we assume it
		// must already be equal to the recovery id.
		plainV = byte(v.Uint64())
	}
	if !crypto.ValidateSignatureValues(plainV, r, s, false) {
		return ErrInvalidSig
	}

	return nil
}

func isProtectedV(V *big.Int) bool {
	if V.BitLen() <= 8 {
		v := V.Uint64()
		return v != 27 && v != 28 && v != 1 && v != 0
	}
	// anything not 27 or 28 is considered protected
	return true
}

// Protected says whether the transaction is replay-protected.
func (tx *Transaction) Protected() bool {
	switch tx := tx.inner.(type) {
	case *LegacyTx:
		return tx.V != nil && isProtectedV(tx.V)
	default:
		return true
	}
}

// Type returns the transaction type.
func (tx *Transaction) Type() uint8 {
	return tx.inner.txType()
}

// ChainId returns the EIP155 chain ID of the transaction. The return value will always be
// non-nil. For legacy transactions which are not replay-protected, the return value is
// zero.
func (tx *Transaction) ChainId() *big.Int {
	return tx.inner.chainID()
}

// Data returns the input data of the transaction.
func (tx *Transaction) Data() []byte { return tx.inner.data() }

// AccessList returns the access list of the transaction.
func (tx *Transaction) AccessList() AccessList { return tx.inner.accessList() }

// Gas returns the gas limit of the transaction.
func (tx *Transaction) Gas() uint64 { return tx.inner.gas() }

// GasPrice returns the gas price of the transaction.
func (tx *Transaction) GasPrice() *big.Int { return new(big.Int).Set(tx.inner.gasPrice()) }

// GasTipCap returns the gasTipCap per gas of the transaction.
func (tx *Transaction) GasTipCap() *big.Int { return new(big.Int).Set(tx.inner.gasTipCap()) }

// GasFeeCap returns the fee cap per gas of the transaction.
func (tx *Transaction) GasFeeCap() *big.Int { return new(big.Int).Set(tx.inner.gasFeeCap()) }

// Value returns the ether amount of the transaction.
func (tx *Transaction) Value() *big.Int { return new(big.Int).Set(tx.inner.value()) }

// Nonce returns the sender account nonce of the transaction.
func (tx *Transaction) Nonce() uint64 { return tx.inner.nonce() }

// To returns the recipient address of the transaction.
// For contract-creation transactions, To returns nil.
func (tx *Transaction) To() *common.Address {
	return copyAddressPtr(tx.inner.to())
}

// IsL1MessageTx returns true if the transaction is an L1 cross-domain tx.
func (tx *Transaction) IsL1MessageTx() bool {
	return tx.Type() == L1MessageTxType
}

// IsMorphTx returns true if the transaction is morph tx.
func (tx *Transaction) IsMorphTx() bool {
	return tx.Type() == MorphTxType
}

// IsMorphTxWithAltFee returns true if the transaction is morph tx with alt fee.
func (tx *Transaction) IsMorphTxWithAltFee() bool {
	return tx.IsMorphTx() && tx.FeeTokenID() != 0
}

// AsL1MessageTx casts the tx into an L1 cross-domain tx.
func (tx *Transaction) AsL1MessageTx() *L1MessageTx {
	if !tx.IsL1MessageTx() {
		return nil
	}
	return tx.inner.(*L1MessageTx)
}

// L1MessageQueueIndex returns the L1 queue index if `tx` is of type `L1MessageTx`.
// It returns 0 otherwise.
func (tx *Transaction) L1MessageQueueIndex() uint64 {
	if !tx.IsL1MessageTx() {
		return 0
	}
	return tx.AsL1MessageTx().QueueIndex
}

// AsMorphTx casts the tx into an morph tx.
func (tx *Transaction) AsMorphTx() *MorphTx {
	if !tx.IsMorphTx() {
		return nil
	}
	return tx.inner.(*MorphTx)
}

func (tx *Transaction) FeeTokenID() uint16 {
	if !tx.IsMorphTx() {
		return 0
	}
	return tx.AsMorphTx().FeeTokenID
}

func (tx *Transaction) FeeLimit() *big.Int {
	if !tx.IsMorphTx() {
		return nil
	}
	return tx.AsMorphTx().FeeLimit
}

// Version returns the version of the MorphTx, or 0 if not a MorphTx.
func (tx *Transaction) Version() uint8 {
	if !tx.IsMorphTx() {
		return 0
	}
	return tx.AsMorphTx().Version
}

// Reference returns the reference of the MorphTx, or nil if not a MorphTx.
func (tx *Transaction) Reference() *common.Reference {
	if !tx.IsMorphTx() {
		return nil
	}
	return tx.AsMorphTx().Reference
}

// Memo returns the memo of the MorphTx, or nil if not a MorphTx.
func (tx *Transaction) Memo() *[]byte {
	if !tx.IsMorphTx() {
		return nil
	}
	return tx.AsMorphTx().Memo
}

// validateMorphTxFeeLimit rejects a fee limit that does not fit in 256 bits.
// It is applied both when decoding and in ValidateMorphTxVersion.
func validateMorphTxFeeLimit(feeLimit *big.Int) error {
	if feeLimit != nil && feeLimit.BitLen() > 256 {
		return ErrMorphTxFeeLimitVeryHigh
	}
	return nil
}

// ValidateMorphTxVersion validates the MorphTx version, memo length, and associated field requirements.
// Rules:
//   - Memo must not exceed MaxMemoLength bytes
//   - FeeLimit must fit in 256 bits
//   - Version 0 (legacy format): FeeTokenID must be > 0, Reference and Memo must not be set
//   - Version 1 (with Reference/Memo): FeeTokenID, Reference, Memo are all optional;
//     if FeeTokenID is 0, FeeLimit must not be set
//   - Version 0 and 1 must not carry a non-empty AuthList
//   - Version 2 (with AuthList): version 1 rules; the authorization list may be
//     empty, and contract creation is only rejected for a non-empty list
//   - Other versions: not supported
//
// Returns nil if the transaction is not a MorphTx or if all checks pass.
func (tx *Transaction) ValidateMorphTxVersion() error {
	if !tx.IsMorphTx() {
		return nil
	}
	morphTx := tx.AsMorphTx()

	if err := validateMorphTxFeeLimit(morphTx.FeeLimit); err != nil {
		return err
	}

	switch morphTx.Version {
	case MorphTxVersion0:
		// Version 0 requires FeeTokenID > 0 (legacy format used for alt-fee transactions)
		if morphTx.FeeTokenID == 0 ||
			morphTx.Reference != nil && *morphTx.Reference != (common.Reference{}) ||
			morphTx.Memo != nil && len(*morphTx.Memo) > 0 {
			return ErrMorphTxV0IllegalExtraParams
		}
		if len(morphTx.AuthList) > 0 {
			return ErrMorphTxAuthListRequiresV2
		}
	case MorphTxVersion1:
		// Version 1: FeeTokenID, Reference, Memo are all optional
		// If FeeTokenID is 0, FeeLimit must not be set
		if morphTx.FeeTokenID == 0 && morphTx.FeeLimit != nil && morphTx.FeeLimit.Sign() != 0 {
			return ErrMorphTxIllegalExtraParams
		}
		// Validate memo length
		if morphTx.Memo != nil && len(*morphTx.Memo) > common.MaxMemoLength {
			return ErrMemoTooLong
		}
		if len(morphTx.AuthList) > 0 {
			return ErrMorphTxAuthListRequiresV2
		}
	case MorphTxVersion2:
		// Version 2 inherits version 1 field rules and adds EIP-7702 authorizations.
		if morphTx.FeeTokenID == 0 && morphTx.FeeLimit != nil && morphTx.FeeLimit.Sign() != 0 {
			return ErrMorphTxIllegalExtraParams
		}
		if morphTx.Memo != nil && len(*morphTx.Memo) > common.MaxMemoLength {
			return ErrMemoTooLong
		}
		// An empty authorization list is legal. The transaction remains v2,
		// while EIP-7702 restrictions apply only when the list carries entries.
		if len(morphTx.AuthList) > 0 && morphTx.To == nil {
			return ErrMorphTxV2ContractCreation
		}
	default:
		return ErrMorphTxUnsupportedVersion
	}
	return nil
}

// Cost returns gas * gasPrice + value.
func (tx *Transaction) Cost() *big.Int {
	total := tx.GasFee()
	total.Add(total, tx.Value())
	return total
}

// GasFee returns gas * gasPrice.
func (tx *Transaction) GasFee() *big.Int {
	return new(big.Int).Mul(tx.GasPrice(), new(big.Int).SetUint64(tx.Gas()))
}

// RawSignatureValues returns the V, R, S signature values of the transaction.
// The return values should not be modified by the caller.
func (tx *Transaction) RawSignatureValues() (v, r, s *big.Int) {
	return tx.inner.rawSignatureValues()
}

// GasFeeCapCmp compares the fee cap of two transactions.
func (tx *Transaction) GasFeeCapCmp(other *Transaction) int {
	return tx.inner.gasFeeCap().Cmp(other.inner.gasFeeCap())
}

// GasFeeCapIntCmp compares the fee cap of the transaction against the given fee cap.
func (tx *Transaction) GasFeeCapIntCmp(other *big.Int) int {
	return tx.inner.gasFeeCap().Cmp(other)
}

// GasTipCapCmp compares the gasTipCap of two transactions.
func (tx *Transaction) GasTipCapCmp(other *Transaction) int {
	return tx.inner.gasTipCap().Cmp(other.inner.gasTipCap())
}

// GasTipCapIntCmp compares the gasTipCap of the transaction against the given gasTipCap.
func (tx *Transaction) GasTipCapIntCmp(other *big.Int) int {
	return tx.inner.gasTipCap().Cmp(other)
}

// EffectiveGasTip returns the effective miner gasTipCap for the given base fee.
// Note: if the effective gasTipCap is negative, this method returns both error
// the actual negative value, _and_ ErrGasFeeCapTooLow
func (tx *Transaction) EffectiveGasTip(baseFee *big.Int) (*big.Int, error) {
	if tx.IsL1MessageTx() {
		return new(big.Int), nil
	}
	if baseFee == nil {
		return tx.GasTipCap(), nil
	}
	var err error
	gasFeeCap := tx.GasFeeCap()
	if gasFeeCap.Cmp(baseFee) == -1 {
		err = ErrGasFeeCapTooLow
	}

	return math.BigMin(tx.GasTipCap(), gasFeeCap.Sub(gasFeeCap, baseFee)), err
}

// EffectiveGasTipValue is identical to EffectiveGasTip, but does not return an
// error in case the effective gasTipCap is negative
func (tx *Transaction) EffectiveGasTipValue(baseFee *big.Int) *big.Int {
	effectiveTip, _ := tx.EffectiveGasTip(baseFee)
	return effectiveTip
}

// EffectiveGasTipCmp compares the effective gasTipCap of two transactions assuming the given base fee.
func (tx *Transaction) EffectiveGasTipCmp(other *Transaction, baseFee *big.Int) int {
	if baseFee == nil {
		return tx.GasTipCapCmp(other)
	}
	return tx.EffectiveGasTipValue(baseFee).Cmp(other.EffectiveGasTipValue(baseFee))
}

// EffectiveGasTipIntCmp compares the effective gasTipCap of a transaction to the given gasTipCap.
func (tx *Transaction) EffectiveGasTipIntCmp(other *big.Int, baseFee *big.Int) int {
	if baseFee == nil {
		return tx.GasTipCapIntCmp(other)
	}
	return tx.EffectiveGasTipValue(baseFee).Cmp(other)
}

// BlobGas returns the blob gas limit of the transaction for blob transactions, 0 otherwise.
func (tx *Transaction) BlobGas() uint64 {
	if blobtx, ok := tx.inner.(*BlobTx); ok {
		return blobtx.blobGas()
	}
	return 0
}

// BlobGasFeeCap returns the blob gas fee cap per blob gas of the transaction for blob transactions, nil otherwise.
func (tx *Transaction) BlobGasFeeCap() *big.Int {
	if blobtx, ok := tx.inner.(*BlobTx); ok {
		return blobtx.BlobFeeCap.ToBig()
	}
	return nil
}

// BlobHashes returns the hashes of the blob commitments for blob transactions, nil otherwise.
func (tx *Transaction) BlobHashes() []common.Hash {
	if blobtx, ok := tx.inner.(*BlobTx); ok {
		return blobtx.BlobHashes
	}
	return nil
}

// BlobTxSidecar returns the sidecar of a blob transaction, nil otherwise.
func (tx *Transaction) BlobTxSidecar() *BlobTxSidecar {
	if blobtx, ok := tx.inner.(*BlobTx); ok {
		return blobtx.Sidecar
	}
	return nil
}

// BlobGasFeeCapCmp compares the blob fee cap of two transactions.
func (tx *Transaction) BlobGasFeeCapCmp(other *Transaction) int {
	return tx.BlobGasFeeCap().Cmp(other.BlobGasFeeCap())
}

// BlobGasFeeCapIntCmp compares the blob fee cap of the transaction against the given blob fee cap.
func (tx *Transaction) BlobGasFeeCapIntCmp(other *big.Int) int {
	return tx.BlobGasFeeCap().Cmp(other)
}

// WithoutBlobTxSidecar returns a copy of tx with the blob sidecar removed.
func (tx *Transaction) WithoutBlobTxSidecar() *Transaction {
	blobtx, ok := tx.inner.(*BlobTx)
	if !ok {
		return tx
	}
	cpy := &Transaction{
		inner: blobtx.withoutSidecar(),
		time:  tx.time,
	}
	// Note: tx.size cache not carried over because the sidecar is included in size!
	if h := tx.hash.Load(); h != nil {
		cpy.hash.Store(h)
	}
	if f := tx.from.Load(); f != nil {
		cpy.from.Store(f)
	}
	return cpy
}

// SetCodeAuthorizations returns the authorizations list of the transaction.
func (tx *Transaction) SetCodeAuthorizations() []SetCodeAuthorization {
	switch inner := tx.inner.(type) {
	case *SetCodeTx:
		return inner.AuthList
	case *MorphTx:
		// Preserve the v2 transaction structure. The execution-layer Message
		// projection decides whether an empty list enables EIP-7702 processing.
		if inner.Version == MorphTxVersion2 {
			return inner.AuthList
		}
		return nil
	default:
		return nil
	}
}

// messageAuthorizations converts structural transaction data to execution
// semantics. An empty MorphTx v2 list disables only EIP-7702 processing; the
// Message remains version 2.
func messageAuthorizations(version uint8, auths []SetCodeAuthorization) []SetCodeAuthorization {
	if version == MorphTxVersion2 && len(auths) == 0 {
		return nil
	}
	return auths
}

// SetCodeAuthorities returns a list of unique authorities from the
// authorization list.
func (tx *Transaction) SetCodeAuthorities() []common.Address {
	authList := tx.SetCodeAuthorizations()
	if authList == nil {
		return nil
	}
	var (
		marks = make(map[common.Address]bool)
		auths = make([]common.Address, 0, len(authList))
	)
	for _, auth := range authList {
		if addr, err := auth.Authority(); err == nil {
			if marks[addr] {
				continue
			}
			marks[addr] = true
			auths = append(auths, addr)
		}
	}
	return auths
}

// Hash returns the transaction hash.
func (tx *Transaction) Hash() common.Hash {
	if hash := tx.hash.Load(); hash != nil {
		return *hash
	}

	var h common.Hash
	if tx.Type() == LegacyTxType {
		h = rlpHash(tx.inner)
	} else {
		h = prefixedRlpHash(tx.Type(), tx.inner)
	}
	tx.hash.Store(&h)
	return h
}

// Size returns the true encoded storage size of the transaction, either by encoding
// and returning it, or returning a previously cached value.
func (tx *Transaction) Size() common.StorageSize {
	if size := tx.size.Load(); size != nil {
		return *size
	}

	// Cache miss, encode and cache.
	// Note we rely on the assumption that all tx.inner values are RLP-encoded!
	c := writeCounter(0)
	rlp.Encode(&c, &tx.inner)
	size := common.StorageSize(c)

	// For blob transactions, add the size of the blob content and the outer list of the
	// tx + sidecar encoding.
	if sc := tx.BlobTxSidecar(); sc != nil {
		size += common.StorageSize(rlp.ListSize(sc.encodedSize()))
	}

	// For typed transactions, the encoding also includes the leading type byte.
	if tx.Type() != LegacyTxType {
		size += 1
	}

	tx.size.Store(&size)
	return size
}

// WithSignature returns a new transaction with the given signature.
// This signature needs to be in the [R || S || V] format where V is 0 or 1.
func (tx *Transaction) WithSignature(signer Signer, sig []byte) (*Transaction, error) {
	r, s, v, err := signer.SignatureValues(tx, sig)
	if err != nil {
		return nil, err
	}
	if r == nil || s == nil || v == nil {
		return nil, fmt.Errorf("%w: r: %s, s: %s, v: %s", ErrInvalidSig, r, s, v)
	}
	cpy := tx.inner.copy()
	cpy.setSignatureValues(signer.ChainID(), v, r, s)
	return &Transaction{inner: cpy, time: tx.time}, nil
}

// Transactions implements DerivableList for transactions.
type Transactions []*Transaction

// Len returns the length of s.
func (s Transactions) Len() int { return len(s) }

// EncodeIndex encodes the i'th transaction to w. Note that this does not check for errors
// because we assume that *Transaction will only ever contain valid txs that were either
// constructed by decoding or via public API in this package.
func (s Transactions) EncodeIndex(i int, w *bytes.Buffer) {
	tx := s[i]
	if tx.Type() == LegacyTxType {
		rlp.Encode(w, tx.inner)
	} else {
		tx.encodeTyped(w)
	}
}

// TxDifference returns a new set which is the difference between a and b.
func TxDifference(a, b Transactions) Transactions {
	keep := make(Transactions, 0, len(a))

	remove := make(map[common.Hash]struct{})
	for _, tx := range b {
		remove[tx.Hash()] = struct{}{}
	}

	for _, tx := range a {
		if _, ok := remove[tx.Hash()]; !ok {
			keep = append(keep, tx)
		}
	}

	return keep
}

// TxByNonce implements the sort interface to allow sorting a list of transactions
// by their nonces. This is usually only useful for sorting transactions from a
// single account, otherwise a nonce comparison doesn't make much sense.
type TxByNonce Transactions

func (s TxByNonce) Len() int           { return len(s) }
func (s TxByNonce) Less(i, j int) bool { return s[i].Nonce() < s[j].Nonce() }
func (s TxByNonce) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }

// TxWithMinerFee wraps a transaction with its gas price or effective miner gasTipCap
type TxWithMinerFee struct {
	tx       *Transaction
	minerFee *big.Int
}

// NewTxWithMinerFee creates a wrapped transaction, calculating the effective
// miner gasTipCap if a base fee is provided.
// Returns error in case of a negative effective miner gasTipCap.
func NewTxWithMinerFee(tx *Transaction, baseFee *big.Int) (*TxWithMinerFee, error) {
	minerFee, err := tx.EffectiveGasTip(baseFee)
	if err != nil {
		return nil, err
	}
	return &TxWithMinerFee{
		tx:       tx,
		minerFee: minerFee,
	}, nil
}

// TxByPriceAndTime implements both the sort and the heap interface, making it useful
// for all at once sorting as well as individually adding and removing elements.
type TxByPriceAndTime []*TxWithMinerFee

func (s TxByPriceAndTime) Len() int { return len(s) }
func (s TxByPriceAndTime) Less(i, j int) bool {
	// If the prices are equal, use the time the transaction was first seen for
	// deterministic sorting
	cmp := s[i].minerFee.Cmp(s[j].minerFee)
	if cmp == 0 {
		return s[i].tx.time.Before(s[j].tx.time)
	}
	return cmp > 0
}
func (s TxByPriceAndTime) Swap(i, j int) { s[i], s[j] = s[j], s[i] }

func (s *TxByPriceAndTime) Push(x interface{}) {
	*s = append(*s, x.(*TxWithMinerFee))
}

func (s *TxByPriceAndTime) Pop() interface{} {
	old := *s
	n := len(old)
	x := old[n-1]
	*s = old[0 : n-1]
	return x
}

// TransactionsByPriceAndNonce represents a set of transactions that can return
// transactions in a profit-maximizing sorted order, while supporting removing
// entire batches of transactions for non-executable accounts.
type TransactionsByPriceAndNonce struct {
	txs     map[common.Address]Transactions // Per account nonce-sorted list of transactions
	heads   TxByPriceAndTime                // Next transaction for each unique account (price heap)
	signer  Signer                          // Signer for the set of transactions
	baseFee *big.Int                        // Current base fee
}

// NewTransactionsByPriceAndNonce creates a transaction set that can retrieve
// price sorted transactions in a nonce-honouring way.
//
// Note, the input map is reowned so the caller should not interact any more with
// if after providing it to the constructor.
func NewTransactionsByPriceAndNonce(signer Signer, txs map[common.Address]Transactions, baseFee *big.Int) *TransactionsByPriceAndNonce {
	// Initialize a price and received time based heap with the head transactions
	heads := make(TxByPriceAndTime, 0, len(txs))
	for from, accTxs := range txs {
		acc, _ := Sender(signer, accTxs[0])
		wrapped, err := NewTxWithMinerFee(accTxs[0], baseFee)
		// Remove transaction if sender doesn't match from, or if wrapping fails.
		if acc != from || err != nil {
			delete(txs, from)
			continue
		}
		heads = append(heads, wrapped)
		txs[from] = accTxs[1:]
	}
	heap.Init(&heads)

	// Assemble and return the transaction set
	return &TransactionsByPriceAndNonce{
		txs:     txs,
		heads:   heads,
		signer:  signer,
		baseFee: baseFee,
	}
}

// Peek returns the next transaction by price.
func (t *TransactionsByPriceAndNonce) Peek() *Transaction {
	if len(t.heads) == 0 {
		return nil
	}
	return t.heads[0].tx
}

// Shift replaces the current best head with the next one from the same account.
func (t *TransactionsByPriceAndNonce) Shift() {
	acc, _ := Sender(t.signer, t.heads[0].tx)
	if txs, ok := t.txs[acc]; ok && len(txs) > 0 {
		if wrapped, err := NewTxWithMinerFee(txs[0], t.baseFee); err == nil {
			t.heads[0], t.txs[acc] = wrapped, txs[1:]
			heap.Fix(&t.heads, 0)
			return
		}
	}
	heap.Pop(&t.heads)
}

// Pop removes the best transaction, *not* replacing it with the next one from
// the same account. This should be used when a transaction cannot be executed
// and hence all subsequent ones should be discarded from the same account.
func (t *TransactionsByPriceAndNonce) Pop() {
	heap.Pop(&t.heads)
}

// Message is a fully derived transaction and implements core.Message
//
// NOTE: In a future PR this will be removed.
type Message struct {
	to                    *common.Address
	from                  common.Address
	nonce                 uint64
	amount                *big.Int
	gasLimit              uint64
	gasPrice              *big.Int
	gasFeeCap             *big.Int
	gasTipCap             *big.Int
	data                  []byte
	accessList            AccessList
	isFake                bool
	isL1MessageTx         bool
	setCodeAuthorizations []SetCodeAuthorization
	feeTokenID            uint16
	feeLimit              *big.Int
	version               uint8
	reference             *common.Reference
	memo                  *[]byte
}

func NewMessage(
	from common.Address,
	to *common.Address,
	nonce uint64,
	amount *big.Int,
	gasLimit uint64,
	gasPrice *big.Int,
	gasFeeCap *big.Int,
	gasTipCap *big.Int,
	feeTokenID uint16,
	feeLimit *big.Int,
	version uint8,
	reference *common.Reference,
	memo *[]byte,
	data []byte,
	accessList AccessList,
	authList []SetCodeAuthorization,
	isFake bool,
) Message {
	return Message{
		from:       from,
		to:         to,
		nonce:      nonce,
		amount:     amount,
		gasLimit:   gasLimit,
		gasPrice:   gasPrice,
		gasFeeCap:  gasFeeCap,
		gasTipCap:  gasTipCap,
		data:       data,
		accessList: accessList,
		// Message uses nil as the "do not process EIP-7702" execution flag.
		setCodeAuthorizations: messageAuthorizations(version, authList),
		isFake:                isFake,
		isL1MessageTx:         false,
		feeTokenID:            feeTokenID,
		feeLimit:              feeLimit,
		version:               version,
		reference:             reference,
		memo:                  memo,
	}
}

// AsMessage returns the transaction as a core.Message.
func (tx *Transaction) AsMessage(s Signer, baseFee *big.Int) (Message, error) {
	msg := Message{
		nonce:         tx.Nonce(),
		gasLimit:      tx.Gas(),
		gasPrice:      tx.GasPrice(),
		gasFeeCap:     tx.GasFeeCap(),
		gasTipCap:     tx.GasTipCap(),
		to:            tx.To(),
		amount:        tx.Value(),
		data:          tx.Data(),
		accessList:    tx.AccessList(),
		isFake:        false,
		isL1MessageTx: tx.IsL1MessageTx(),
		// Preserve version while projecting an empty v2 list to Message nil.
		setCodeAuthorizations: messageAuthorizations(tx.Version(), tx.SetCodeAuthorizations()),
		feeTokenID:            tx.FeeTokenID(),
		version:               tx.Version(),
		reference:             tx.Reference(),
		memo:                  tx.Memo(),
	}
	// If baseFee provided, set gasPrice to effectiveGasPrice.
	if baseFee != nil {
		msg.gasPrice = math.BigMin(msg.gasPrice.Add(msg.gasTipCap, baseFee), msg.gasFeeCap)
	}

	if err := tx.ValidateMorphTxVersion(); err != nil {
		return Message{}, err
	}

	if fl := tx.FeeLimit(); fl != nil {
		msg.feeLimit = new(big.Int).Set(fl)
	}

	var err error
	msg.from, err = Sender(s, tx)
	return msg, err
}

func (m Message) From() common.Address                          { return m.from }
func (m Message) To() *common.Address                           { return m.to }
func (m Message) GasPrice() *big.Int                            { return m.gasPrice }
func (m Message) GasFeeCap() *big.Int                           { return m.gasFeeCap }
func (m Message) GasTipCap() *big.Int                           { return m.gasTipCap }
func (m Message) Value() *big.Int                               { return m.amount }
func (m Message) Gas() uint64                                   { return m.gasLimit }
func (m Message) Nonce() uint64                                 { return m.nonce }
func (m Message) Data() []byte                                  { return m.data }
func (m Message) AccessList() AccessList                        { return m.accessList }
func (m Message) IsFake() bool                                  { return m.isFake }
func (m Message) IsL1MessageTx() bool                           { return m.isL1MessageTx }
func (m Message) SetCodeAuthorizations() []SetCodeAuthorization { return m.setCodeAuthorizations }
func (m Message) FeeTokenID() uint16                            { return m.feeTokenID }
func (m Message) FeeLimit() *big.Int                            { return m.feeLimit }
func (m Message) Version() uint8                                { return m.version }
func (m Message) Reference() *common.Reference                  { return m.reference }
func (m Message) Memo() *[]byte                                 { return m.memo }

// copyAddressPtr copies an address.
func copyAddressPtr(a *common.Address) *common.Address {
	if a == nil {
		return nil
	}
	cpy := *a
	return &cpy
}

// copyReferencePtr copies a common.Reference and returns a pointer to the copy.
func copyReferencePtr(h *common.Reference) *common.Reference {
	if h == nil {
		return nil
	}
	cpy := *h
	return &cpy
}

// copyBytesPtr creates a deep copy of a byte slice pointer.
func copyBytesPtr(b *[]byte) *[]byte {
	if b == nil {
		return nil
	}
	cpy := make([]byte, len(*b))
	copy(cpy, *b)
	return &cpy
}

type SkippedTransaction struct {
	Tx     *Transaction
	Reason string
}
