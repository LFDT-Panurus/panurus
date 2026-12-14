/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package pagination_test

import (
	"math"
	"testing"

	. "github.com/onsi/gomega"

	q "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/pagination"
	"github.com/LFDT-Panurus/panurus/token/services/utils"
)

func TestOffsetSimple(t *testing.T) { //nolint:paralleltest
	RegisterTestingT(t)

	query, args := q.Select().
		AllFields().
		From(q.Table("test")).
		Paginated(utils.MustGet(pagination.Offset(2, 10))).
		FormatPaginated(nil, pagination.NewDefaultInterpreter())

	Expect(query).To(Equal("SELECT * FROM test LIMIT $1 OFFSET $2"))
	Expect(args).To(ConsistOf(10, 2))
}

func TestOffsetFromRaw(t *testing.T) { //nolint:paralleltest
	RegisterTestingT(t)

	orig, err := pagination.Offset(20, 10)
	Expect(err).ToNot(HaveOccurred())
	raw, err := orig.Serialize()
	Expect(err).ToNot(HaveOccurred())

	restored, err := pagination.OffsetFromRaw(raw)
	Expect(err).ToNot(HaveOccurred())
	Expect(restored.Equal(orig)).To(BeTrue())

	_, err = pagination.OffsetFromRaw([]byte(`{"offset":-1,"pageSize":10}`))
	Expect(err).To(MatchError(ContainSubstring("offset must not be negative")))

	_, err = pagination.OffsetFromRaw([]byte(`{"offset":0,"pageSize":-5}`))
	Expect(err).To(MatchError(ContainSubstring("page size must not be negative")))

	_, err = pagination.OffsetFromRaw([]byte(`not json`))
	Expect(err).To(HaveOccurred())
}

func TestOffsetOverflowRejected(t *testing.T) { //nolint:paralleltest
	RegisterTestingT(t)

	p, err := pagination.Offset(0, 100)
	Expect(err).ToNot(HaveOccurred())

	_, err = p.GoToPage((math.MaxInt/100)*2 + 2)
	Expect(err).To(MatchError(ContainSubstring("overflow")))

	_, err = p.GoBack(math.MinInt)
	Expect(err).To(MatchError(ContainSubstring("overflow")))

	huge, err := pagination.Offset(math.MaxInt-10, 100)
	Expect(err).ToNot(HaveOccurred())
	_, err = huge.Next()
	Expect(err).To(MatchError(ContainSubstring("overflow")))

	oversized := make([]byte, (64<<10)+1)
	_, err = pagination.OffsetFromRaw(oversized)
	Expect(err).To(MatchError(ContainSubstring("exceeds maximum")))
}

func FuzzOffsetFromRaw(f *testing.F) {
	f.Add([]byte(`{"offset":0,"pageSize":10}`))
	f.Add([]byte(`{"offset":-1,"pageSize":10}`))
	f.Add([]byte(`{"offset":0,"pageSize":-5}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(``))
	f.Add([]byte(`not json`))
	f.Fuzz(func(_ *testing.T, data []byte) {
		p, err := pagination.OffsetFromRaw(data)
		if err != nil {
			return
		}
		_, _ = p.Next()
		_, _ = p.Prev()
	})
}
