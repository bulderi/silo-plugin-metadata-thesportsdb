// Command plugin is the TheSportsDB metadata and artwork provider for Silo.
//
// It focuses on Movies libraries containing standalone sporting events (UFC,
// Boxing, MMA, motorsport, etc.) — either as primary provider via Search or
// below TMDB using filename/folder matching — and also supports optional
// league-as-series mode with air-date episode labels.
package main

import (
	"context"
	_ "embed"
	"errors"
	"math"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"
	"github.com/bulderi/silo-plugin-metadata-thesportsdb/provider"
)

// version is set at build time via -ldflags "-X main.version=...".
var version string

//go:embed manifest.json
var manifestJSON []byte

type metadataServer struct {
	pluginv1.UnimplementedMetadataProviderServer
	client *provider.Client
}

func (s *metadataServer) configure(_ context.Context, entries []*pluginv1.ConfigEntry) error {
	s.client.SetConfig(configFromEntries(entries))
	return nil
}

func (s *metadataServer) Search(ctx context.Context, req *pluginv1.SearchMetadataRequest) (*pluginv1.SearchMetadataResponse, error) {
	results, err := s.client.Search(ctx, provider.SearchRequest{
		Query:       req.GetQuery(),
		ItemType:    req.GetItemType(),
		Year:        int(req.GetYear()),
		ProviderIDs: stringMapFromStruct(req.GetProviderIds()),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}

	out := make([]*pluginv1.ProviderSearchResult, 0, len(results))
	for _, r := range results {
		out = append(out, &pluginv1.ProviderSearchResult{
			ProviderId:       r.ProviderID,
			Title:            r.Title,
			OriginalTitle:    r.OriginalTitle,
			TitleAliases:     protoAliases(r.TitleAliases),
			TitleLanguage:    r.TitleLanguage,
			OriginalLanguage: r.OriginalLanguage,
			Year:             clampInt32(r.Year),
			ImageUrl:         r.ImageURL,
			Overview:         r.Overview,
			ProviderIds:      ownID(r.ProviderID),
		})
	}
	return &pluginv1.SearchMetadataResponse{Results: out}, nil
}

func (s *metadataServer) GetMetadata(ctx context.Context, req *pluginv1.GetMetadataRequest) (*pluginv1.GetMetadataResponse, error) {
	result, err := s.client.GetMetadata(ctx, provider.MetadataRequest{
		ProviderID:  req.GetProviderId(),
		ProviderIDs: stringMapFromStruct(req.GetProviderIds()),
		ItemType:    req.GetItemType(),
		FilePath:    req.GetFilePath(),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}
	if result == nil {
		return &pluginv1.GetMetadataResponse{}, nil
	}

	return &pluginv1.GetMetadataResponse{Item: metadataItemFromResult(result)}, nil
}

func (s *metadataServer) GetImages(ctx context.Context, req *pluginv1.GetImagesRequest) (*pluginv1.GetImagesResponse, error) {
	var season *int
	if req.SeasonNumber != nil {
		v := int(req.GetSeasonNumber())
		season = &v
	}
	images, err := s.client.GetImages(ctx, provider.ImageRequest{
		ProviderID:   req.GetProviderId(),
		ProviderIDs:  stringMapFromStruct(req.GetProviderIds()),
		ItemType:     req.GetItemType(),
		SeasonNumber: season,
	})
	if err != nil {
		return nil, lookupStatus(err)
	}

	records := make([]*pluginv1.ImageRecord, 0, len(images))
	for _, img := range images {
		records = append(records, &pluginv1.ImageRecord{
			Kind:     img.Kind,
			Url:      img.URL,
			Language: img.Language,
			Metadata: &structpb.Struct{Fields: map[string]*structpb.Value{"rating": structpb.NewNumberValue(img.Rating)}},
		})
	}
	return &pluginv1.GetImagesResponse{Images: records}, nil
}

func (s *metadataServer) GetSeasons(ctx context.Context, req *pluginv1.GetSeasonsRequest) (*pluginv1.GetSeasonsResponse, error) {
	seasons, err := s.client.GetSeasons(ctx, provider.SeasonsRequest{
		SeriesProviderID: req.GetSeriesProviderId(),
		ProviderIDs:      stringMapFromStruct(req.GetProviderIds()),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}

	records := make([]*pluginv1.SeasonRecord, 0, len(seasons))
	for _, season := range seasons {
		records = append(records, &pluginv1.SeasonRecord{
			ProviderId:   season.ProviderID,
			ProviderIds:  ownID(season.ProviderID),
			SeasonNumber: clampInt32(season.SeasonNumber),
			Title:        season.Title,
			AirDate:      season.AirDate,
		})
	}
	return &pluginv1.GetSeasonsResponse{Seasons: records}, nil
}

func (s *metadataServer) GetEpisodes(ctx context.Context, req *pluginv1.GetEpisodesRequest) (*pluginv1.GetEpisodesResponse, error) {
	episodes, err := s.client.GetEpisodes(ctx, provider.EpisodesRequest{
		SeriesProviderID: req.GetSeriesProviderId(),
		ProviderIDs:      stringMapFromStruct(req.GetProviderIds()),
		SeasonNumber:     int(req.GetSeasonNumber()),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}

	records := make([]*pluginv1.EpisodeRecord, 0, len(episodes))
	for _, ep := range episodes {
		records = append(records, &pluginv1.EpisodeRecord{
			ProviderId:       ep.ProviderID,
			ProviderIds:      ownID(ep.ProviderID),
			SeasonNumber:     clampInt32(ep.SeasonNumber),
			EpisodeNumber:    clampInt32(ep.EpisodeNumber),
			Title:            ep.Title,
			TitleLanguage:    ep.TitleLanguage,
			Overview:         ep.Overview,
			OverviewLanguage: ep.OverviewLanguage,
			AirDate:          ep.AirDate,
			StillPath:        ep.StillURL,
		})
	}
	return &pluginv1.GetEpisodesResponse{Episodes: records}, nil
}

// ResolveImageURL validates and echoes remote HTTPS artwork URLs hosted by
// TheSportsDB; non-TheSportsDB or local paths return empty.
func (s *metadataServer) ResolveImageURL(_ context.Context, req *pluginv1.ResolveImageURLRequest) (*pluginv1.ResolveImageURLResponse, error) {
	if resolved := provider.SanitizeArtworkURL(req.GetPath()); resolved != "" {
		return &pluginv1.ResolveImageURLResponse{Url: resolved}, nil
	}
	return &pluginv1.ResolveImageURLResponse{}, nil
}

func (s *metadataServer) ResolveImageURLs(_ context.Context, req *pluginv1.ResolveImageURLsRequest) (*pluginv1.ResolveImageURLsResponse, error) {
	resolved := make(map[string]string, len(req.GetPaths()))
	for _, raw := range req.GetPaths() {
		if u := provider.SanitizeArtworkURL(raw); u != "" {
			resolved[raw] = u
		}
	}
	return &pluginv1.ResolveImageURLsResponse{Urls: resolved}, nil
}

func lookupStatus(err error) error {
	var code codes.Code
	switch {
	case errors.Is(err, provider.ErrRateLimited):
		code = codes.ResourceExhausted
	case errors.Is(err, provider.ErrKeyRejected):
		code = codes.Unauthenticated
	case errors.Is(err, provider.ErrUnavailable):
		code = codes.Unavailable
	case errors.Is(err, provider.ErrUnusableAnswer):
		code = codes.Internal
	default:
		return status.FromContextError(err).Err()
	}
	return status.Error(code, err.Error())
}

func main() {
	server := &metadataServer{client: newClient()}
	runtime.ServeManifestWithOptions(manifestJSON, version,
		runtime.CapabilityServers{MetadataProvider: server},
		runtime.WithConfigure(server.configure),
	)
}

func newClient() *provider.Client {
	userAgent := "silo-plugin-metadata-thesportsdb"
	if version != "" {
		userAgent += "/" + version
	}
	return provider.NewClient(provider.NewAPIClient(provider.WithUserAgent(userAgent)), provider.DefaultConfig())
}

func configFromEntries(entries []*pluginv1.ConfigEntry) provider.Config {
	cfg := provider.DefaultConfig()
	for _, entry := range entries {
		if entry == nil || entry.GetValue() == nil {
			continue
		}
		m := entry.GetValue().AsMap()
		switch entry.GetKey() {
		case "api":
			if v, ok := m["api_key"].(string); ok {
				cfg.APIKey = strings.TrimSpace(v)
			}
		case "options":
			if v, ok := m["include_results"].(bool); ok {
				cfg.IncludeResults = v
			}
			if v, ok := m["use_league_badge_as_logo"].(bool); ok {
				cfg.UseLeagueBadgeAsLogo = v
			}
			if v, ok := m["use_thumb_as_backdrop_fallback"].(bool); ok {
				cfg.UseThumbAsBackdropFallback = v
			}
			if v, ok := m["match_by_filepath"].(bool); ok {
				cfg.MatchByFilePath = v
			}
			if v, ok := m["enable_series"].(bool); ok {
				cfg.EnableSeries = v
			}
		}
	}
	return cfg
}

func metadataItemFromResult(result *provider.Result) *pluginv1.MetadataItem {
	videos := make([]*pluginv1.VideoRecord, 0, len(result.Videos))
	for _, v := range result.Videos {
		videos = append(videos, &pluginv1.VideoRecord{
			ProviderKey: v.ProviderKey,
			Kind:        v.Kind,
			Site:        v.Site,
			SiteKey:     v.SiteKey,
			Name:        v.Name,
			Language:    v.Language,
			IsOfficial:  v.IsOfficial,
		})
	}

	return &pluginv1.MetadataItem{
		ProviderId:       result.ProviderID,
		ProviderIds:      ownID(result.ProviderID),
		ItemType:         result.ItemType,
		Title:            result.Title,
		OriginalTitle:    result.OriginalTitle,
		TitleAliases:     protoAliases(result.TitleAliases),
		TitleLanguage:    result.TitleLanguage,
		Overview:         result.Overview,
		OverviewLanguage: result.OverviewLanguage,
		Tagline:          result.Tagline,
		Year:             clampInt32(result.Year),
		ReleaseDate:      result.ReleaseDate,
		FirstAirDate:     result.FirstAirDate,
		SeasonCount:      clampInt32(result.SeasonCount),
		Genres:           result.Genres,
		Studios:          result.Studios,
		Countries:        result.Countries,
		OriginalLanguage: result.OriginalLanguage,
		Metadata:         metadataStruct(result),
		Videos:           videos,
		PosterPath:       result.PosterURL,
		BackdropPath:     result.BackdropURL,
		LogoPath:         result.LogoURL,
	}
}

func metadataStruct(result *provider.Result) *structpb.Struct {
	fields := map[string]*structpb.Value{}
	if len(result.Keywords) > 0 {
		list := &structpb.ListValue{}
		for _, keyword := range result.Keywords {
			list.Values = append(list.Values, structpb.NewStringValue(keyword))
		}
		fields["keywords"] = structpb.NewListValue(list)
	}
	if result.EpisodeLabels != "" {
		fields["episode_labels"] = structpb.NewStringValue(result.EpisodeLabels)
	}
	return &structpb.Struct{Fields: fields}
}

func protoAliases(aliases []provider.TitleAlias) []*pluginv1.TitleAlias {
	out := make([]*pluginv1.TitleAlias, 0, len(aliases))
	for _, a := range aliases {
		out = append(out, &pluginv1.TitleAlias{
			Title:    a.Title,
			Language: a.Language,
			Kind:     a.Kind,
		})
	}
	return out
}

func clampInt32(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

// ownID returns the provider IDs of something this plugin identified.
func ownID(id string) *structpb.Struct {
	return &structpb.Struct{Fields: map[string]*structpb.Value{provider.CapabilityID: structpb.NewStringValue(id)}}
}

func stringMapFromStruct(value *structpb.Struct) map[string]string {
	result := make(map[string]string)
	if value == nil {
		return result
	}
	for key, raw := range value.AsMap() {
		text, ok := raw.(string)
		if !ok || text == "" {
			continue
		}
		result[key] = text
	}
	return result
}
