/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package pagination

import (
	"encoding/json"
	"math"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/errors"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
)

type offset struct {
	Offset   int `json:"offset"`
	PageSize int `json:"pageSize"`
}

// Offset creates a pagination using LIMIT/OFFSET.
//
// Note that `OFFSET n` makes the database scan and discard n rows on every page,
// so the cost of fetching a page grows with its distance from the start. It is
// the right choice for random access into a small number of pages; for walking a
// large result set from beginning to end, prefer Keyset.
func Offset(os, pageSize int) (*offset, error) {
	if os < 0 {
		return nil, errors.Errorf("offset must not be negative. Offset: %d", os)
	}
	if pageSize < 0 {
		return nil, errors.Errorf("page size must not be negative. pageSize: %d", pageSize)
	}

	return &offset{Offset: os, PageSize: pageSize}, nil
}

func (p *offset) GoToOffset(os int) (driver.Pagination, error) {
	if os < 0 {
		return Empty(), nil
	}

	return &offset{
		Offset:   os,
		PageSize: p.PageSize,
	}, nil
}

func (k *offset) Serialize() ([]byte, error) {
	ret, err := json.Marshal(k)

	return ret, err
}

// maxSerializedPaginationBytes bounds untrusted serialized pagination tokens
// passed to OffsetFromRaw / KeysetFromRaw before JSON decoding.
const maxSerializedPaginationBytes = 64 << 10

func OffsetFromRaw(raw []byte) (*offset, error) {
	if len(raw) > maxSerializedPaginationBytes {
		return nil, errors.Errorf("serialized offset pagination size %d exceeds maximum %d", len(raw), maxSerializedPaginationBytes)
	}
	var k offset
	if err := json.Unmarshal(raw, &k); err != nil {
		return nil, errors.Wrap(err, "failed unmarshalling offset pagination")
	}

	return Offset(k.Offset, k.PageSize)
}

func (p *offset) GoToPage(pageNum int) (driver.Pagination, error) {
	off, ok := mulInt(pageNum, p.PageSize)
	if !ok {
		return nil, errors.Errorf("pagination offset overflow: pageNum=%d, pageSize=%d", pageNum, p.PageSize)
	}

	return p.GoToOffset(off)
}

func (p *offset) GoForward(numOfpages int) (driver.Pagination, error) {
	delta, ok := mulInt(numOfpages, p.PageSize)
	if !ok {
		return nil, errors.Errorf("pagination offset overflow: numOfPages=%d, pageSize=%d", numOfpages, p.PageSize)
	}
	off, ok := addInt(p.Offset, delta)
	if !ok {
		return nil, errors.Errorf("pagination offset overflow: offset=%d, delta=%d", p.Offset, delta)
	}

	return p.GoToOffset(off)
}

func (p *offset) GoBack(numOfpages int) (driver.Pagination, error) {
	neg, ok := negInt(numOfpages)
	if !ok {
		return nil, errors.Errorf("pagination offset overflow: numOfPages=%d", numOfpages)
	}

	return p.GoForward(neg)
}

func negInt(a int) (int, bool) {
	if a == math.MinInt {
		return 0, false
	}

	return -a, true
}

func addInt(a, b int) (int, bool) {
	if b > 0 && a > math.MaxInt-b {
		return 0, false
	}
	if b < 0 && a < math.MinInt-b {
		return 0, false
	}

	return a + b, true
}

func mulInt(a, b int) (int, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	res := a * b
	if (a == -1 && b == math.MinInt) || (b == -1 && a == math.MinInt) || res/a != b {
		return 0, false
	}

	return res, true
}

func (p *offset) Prev() (driver.Pagination, error) { return p.GoBack(1) }
func (p *offset) Next() (driver.Pagination, error) { return p.GoForward(1) }

// pageSize implements pageSized so ValidateLimited can bound the page uniformly.
func (p *offset) pageSize() int { return p.PageSize }

func (o *offset) Equal(other driver.Pagination) bool {
	otherOffset, ok := other.(*offset)
	if !ok {
		return false
	}

	return o.Offset == otherOffset.Offset &&
		o.PageSize == otherOffset.PageSize
}
