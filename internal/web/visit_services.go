package web

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"vps-node/internal/ipsvc"
	"vps-node/internal/repo"
)

const (
	serviceHostPrefix  = "service:"
	topMergeFetchLimit = 200
)

var visitServices = sync.OnceValue(ipsvc.MustNew)

func labeledVisits(visits []repo.VisitRecord) []visitDTO {
	svc := visitServices()
	items := make([]visitDTO, 0, len(visits))
	for _, v := range visits {
		dto := toVisitDTO(v)
		if s, ok := svc.Lookup(v.DestHost); ok {
			dto.Service = s.Name
			dto.ServiceKey = s.Key
		}
		items = append(items, dto)
	}
	return items
}

func (h *Handler) applyVisitService(ctx context.Context, f repo.VisitFilter, key string) (repo.VisitFilter, error) {
	scope := f
	scope.Host = ""
	scope.Hosts = nil
	hosts, err := h.repo.ListDistinctVisitHosts(ctx, scope)
	if err != nil {
		return repo.VisitFilter{}, err
	}
	svc := visitServices()
	f.Hosts = []string{}
	for _, host := range hosts {
		if s, ok := svc.Lookup(host); ok && s.Key == key {
			f.Hosts = append(f.Hosts, host)
		}
	}
	return f, nil
}

func mergeTopHosts(rows []repo.TopHost, limit int, metric repo.VisitTopMetric) []topHostDTO {
	svc := visitServices()
	index := make(map[string]int, len(rows))
	groups := make([]topHostDTO, 0, len(rows))
	for _, row := range rows {
		dto := topHostDTO{DestHost: row.DestHost, Hits: row.Hits, Upload: row.Upload, Download: row.Download, Total: row.Upload + row.Download}
		key := row.DestHost
		if s, ok := svc.Lookup(row.DestHost); ok {
			key = serviceHostPrefix + s.Key
			dto.DestHost = key
			dto.Service = s.Name
			dto.ServiceKey = s.Key
			dto.Hosts = []string{row.DestHost}
		}
		if i, ok := index[key]; ok {
			groups[i].Hits += row.Hits
			groups[i].Upload += row.Upload
			groups[i].Download += row.Download
			groups[i].Total += row.Upload + row.Download
			groups[i].Hosts = append(groups[i].Hosts, row.DestHost)
			continue
		}
		index[key] = len(groups)
		groups = append(groups, dto)
	}

	rank := func(dto topHostDTO) int64 { return dto.Hits }
	if metric == repo.TopMetricTraffic {
		rank = func(dto topHostDTO) int64 { return dto.Total }
	}
	slices.SortFunc(groups, func(a, b topHostDTO) int {
		if c := cmp.Compare(rank(b), rank(a)); c != 0 {
			return c
		}
		return strings.Compare(a.DestHost, b.DestHost)
	})
	if len(groups) > limit {
		groups = groups[:limit]
	}
	return groups
}
