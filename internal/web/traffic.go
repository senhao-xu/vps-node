package web

import (
	"context"
	"net/http"
	"time"

	"vps-node/internal/repo"
)

// Upper bound for zero-filling bucket gaps; beyond it the raw sparse series is
// returned so an unbounded from/to range cannot inflate the response.
const trafficMaxSeriesBuckets = 2928

func trafficBucketSeconds(bucket string) (int64, error) {
	switch bucket {
	case "":
		return 86400, nil
	case "minute":
		return 60, nil
	case "hour":
		return 3600, nil
	case "day":
		return 86400, nil
	default:
		return 0, errInvalid("invalid bucket, want minute, hour or day")
	}
}

func parseTrafficQuery(r *http.Request) (from, to *time.Time, bucketSeconds int64, err error) {
	if from, err = parseTimeParam(r, "from"); err != nil {
		return nil, nil, 0, err
	}
	if to, err = parseTimeParam(r, "to"); err != nil {
		return nil, nil, 0, err
	}
	bucketSeconds, err = trafficBucketSeconds(r.URL.Query().Get("bucket"))
	if err != nil {
		return nil, nil, 0, err
	}
	return from, to, bucketSeconds, nil
}

func fillTrafficBuckets(buckets []repo.TrafficBucket, from, to *time.Time, bucketSeconds int64) []repo.TrafficBucket {
	// Compare whole unix seconds to match the SQL filter, which is exclusive
	// on to.Unix(): a from/to pair that truncates to the same second selects
	// no rows, so there is nothing to zero-fill.
	if bucketSeconds < 1 || from == nil || to == nil || from.Unix() < 0 || from.Unix() >= to.Unix() {
		return buckets
	}
	start := from.Unix() / bucketSeconds * bucketSeconds
	last := (to.Unix() - 1) / bucketSeconds * bucketSeconds
	span := (last-start)/bucketSeconds + 1
	if span < 1 || span > trafficMaxSeriesBuckets {
		return buckets
	}
	byStart := make(map[int64]repo.TrafficBucket, len(buckets))
	for _, b := range buckets {
		byStart[b.BucketStart.Unix()] = b
	}
	filled := make([]repo.TrafficBucket, 0, span)
	for ts := start; ts <= last; ts += bucketSeconds {
		if b, ok := byStart[ts]; ok {
			filled = append(filled, b)
		} else {
			filled = append(filled, repo.TrafficBucket{BucketStart: time.Unix(ts, 0).UTC()})
		}
	}
	return filled
}

func (h *Handler) buildTrafficSeries(ctx context.Context, filter repo.TrafficFilter, from, to *time.Time, bucketSeconds int64) (trafficSeriesDTO, error) {
	// Totals are accumulated from the bucket aggregates instead of issuing a
	// second SUM query: one full scan instead of two, and upload/download
	// always agree with the rendered series even when ingestion races the
	// read (two separate queries could see different row snapshots).
	buckets, err := h.repo.SumTrafficBuckets(ctx, filter, bucketSeconds)
	if err != nil {
		return trafficSeriesDTO{}, err
	}
	var upload, download int64
	for _, b := range buckets {
		upload += b.U
		download += b.D
	}
	filled := fillTrafficBuckets(buckets, from, to, bucketSeconds)
	series := make([]trafficBucketDTO, 0, len(filled))
	for _, b := range filled {
		series = append(series, trafficBucketDTO{
			BucketStart:   rfc3339(b.BucketStart),
			UploadBytes:   b.U,
			DownloadBytes: b.D,
		})
	}
	return trafficSeriesDTO{
		TotalUploadBytes:   upload,
		TotalDownloadBytes: download,
		Series:             series,
	}, nil
}
