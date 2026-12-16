package app

// Local GeoIP lookup (item 12): coarse country/region/city from a
// DB-IP City Lite CSV kept on the VM (GEOIP_CSV_PATH, .csv or .csv.gz).
// The visitor IP never leaves the server and is never stored — only the
// resulting place name is recorded in analytics, same as before.
// Refresh monthly with deploy/geoip-update.sh (filters to Africa+Gulf
// to stay small on the 908MB VM). Attribution: IP geolocation by DB-IP
// (db-ip.com), CC BY 4.0.

import (
	"compress/gzip"
	"encoding/csv"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
)

type geoRange struct {
	start, end            uint32
	country, region, city string
}

var (
	localGeoOnce   sync.Once
	localGeoRanges []geoRange
)

func ipv4ToUint32(ip net.IP) (uint32, bool) {
	v4 := ip.To4()
	if v4 == nil {
		return 0, false
	}
	return uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3]), true
}

func loadLocalGeo() {
	path := strings.TrimSpace(os.Getenv("GEOIP_CSV_PATH"))
	if path == "" {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	var rdr io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return
		}
		defer gz.Close()
		rdr = gz
	}
	intern := map[string]string{}
	keep := func(s string) string {
		if v, ok := intern[s]; ok {
			return v
		}
		intern[s] = s
		return s
	}
	cr := csv.NewReader(rdr)
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true
	for {
		row, err := cr.Read()
		if err != nil {
			break
		}
		if len(row) < 6 {
			continue
		}
		start, ok1 := ipv4ToUint32(net.ParseIP(strings.TrimSpace(row[0])))
		end, ok2 := ipv4ToUint32(net.ParseIP(strings.TrimSpace(row[1])))
		if !ok1 || !ok2 || end < start {
			continue
		}
		country := strings.TrimSpace(row[3])
		if name, ok := countryNames[country]; ok && name != "" {
			country = name
		}
		localGeoRanges = append(localGeoRanges, geoRange{
			start: start, end: end,
			country: keep(cleanGeoField(country, 60)),
			region:  keep(cleanGeoField(row[4], 60)),
			city:    keep(cleanGeoField(row[5], 60)),
		})
	}
	sort.Slice(localGeoRanges, func(i, j int) bool { return localGeoRanges[i].start < localGeoRanges[j].start })
}

// localGeoLookup resolves an IPv4 address against the local DB.
// Returns empty geoInfo when no DB is configured or no range matches.
func localGeoLookup(ipStr string) geoInfo {
	localGeoOnce.Do(loadLocalGeo)
	if len(localGeoRanges) == 0 {
		return geoInfo{}
	}
	ip, ok := ipv4ToUint32(net.ParseIP(strings.TrimSpace(ipStr)))
	if !ok {
		return geoInfo{}
	}
	i := sort.Search(len(localGeoRanges), func(i int) bool { return localGeoRanges[i].start > ip }) - 1
	if i < 0 {
		return geoInfo{}
	}
	r := localGeoRanges[i]
	if ip > r.end {
		return geoInfo{}
	}
	return geoInfo{Country: r.country, Region: r.region, City: r.city}
}

func localGeoConfigured() bool {
	localGeoOnce.Do(loadLocalGeo)
	return len(localGeoRanges) > 0
}
