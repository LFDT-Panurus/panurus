/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

type fetcher interface {
	FetchPublicParameters(namespace string) ([]byte, error)
}

type publicParamsFetcher struct {
	fetcher   fetcher
	namespace string
}

func NewPublicParamsFetcher(fetcher fetcher, namespace string) *publicParamsFetcher {
	return &publicParamsFetcher{
		fetcher:   fetcher,
		namespace: namespace,
	}
}

func (c *publicParamsFetcher) Fetch() ([]byte, error) {
	return c.fetcher.FetchPublicParameters(c.namespace)
}
