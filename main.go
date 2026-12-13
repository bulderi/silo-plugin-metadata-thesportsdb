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
		Language:    req.GetLanguage(),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}
	if len(results) == 0 {
		return &pluginv1.SearchMetadataResponse{}, nil
	}

	out := make([]*pluginv1.ProviderSearchResult, 0, len(results))
	for _, r := range results {
		ids, err := stringStruct(r.ProviderIDs)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "encode search provider ids: %v", err)
		}
		out = append(out, &pluginv1.ProviderSearchResult{
			ProviderId:       r.ProviderID,
			Title:            r.Title,
			OriginalTitle:    r.OriginalTitle,
			TitleAliases:     protoAliases(r.TitleAliases),
			TitleLanguage:    r.TitleLanguage,
			OriginalLanguage: r.OriginalLanguage,
			Year:             int32(r.Year),
			ImageUrl:         r.ImageURL,
			Overview:         r.Overview,
			ProviderIds:      ids,
		})
	}
	return &pluginv1.SearchMetadataResponse{Results: out}, nil
}

func (s *metadataServer) GetMetadata(ctx context.Context, req *pluginv1.GetMetadataRequest) (*pluginv1.GetMetadataResponse, error) {
	result, err := s.client.GetMetadata(ctx, provider.MetadataRequest{
		ProviderID:  req.GetProviderId(),
		ProviderIDs: stringMapFromStruct(req.GetProviderIds()),
		ItemType:    req.GetItemType(),
		Language:    req.GetLanguage(),
		FilePath:    req.GetFilePath(),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}
	if result == nil {
		return &pluginv1.GetMetadataResponse{}, nil
	}

	item, err := metadataItemFromResult(result)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode metadata item: %v", err)
	}
	return &pluginv1.GetMetadataResponse{Item: item}, nil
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
		Language:     req.GetLanguage(),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}
	if len(images) == 0 {
		return &pluginv1.GetImagesResponse{}, nil
	}

	records := make([]*pluginv1.ImageRecord, 0, len(images))
	for _, img := range images {
		rec := &pluginv1.ImageRecord{
			Kind:     img.Kind,
			Url:      img.URL,
			Language: img.Language,
			Width:    int32(img.Width),
			Height:   int32(img.Height),
		}
		if img.SeasonNumber != nil {
			n := int32(*img.SeasonNumber)
			rec.SeasonNumber = &n
		}
		if img.Rating > 0 {
			md, err := structpb.NewStruct(map[string]any{"rating": img.Rating})
			if err != nil {
				return nil, status.Errorf(codes.Internal, "encode image metadata: %v", err)
			}
			rec.Metadata = md
		}
		records = append(records, rec)
	}
	return &pluginv1.GetImagesResponse{Images: records}, nil
}

func (s *metadataServer) GetSeasons(ctx context.Context, req *pluginv1.GetSeasonsRequest) (*pluginv1.GetSeasonsResponse, error) {
	seasons, err := s.client.GetSeasons(ctx, provider.SeasonsRequest{
		SeriesProviderID: req.GetSeriesProviderId(),
		ProviderIDs:      stringMapFromStruct(req.GetProviderIds()),
		Language:         req.GetLanguage(),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}
	if len(seasons) == 0 {
		return &pluginv1.GetSeasonsResponse{}, nil
	}

	records := make([]*pluginv1.SeasonRecord, 0, len(seasons))
	for _, season := range seasons {
		ids, err := stringStruct(map[string]string{"thesportsdb": season.ProviderID})
		if err != nil {
			return nil, status.Errorf(codes.Internal, "encode season provider ids: %v", err)
		}
		records = append(records, &pluginv1.SeasonRecord{
			ProviderId:   season.ProviderID,
			ProviderIds:  ids,
			SeasonNumber: int32(season.SeasonNumber),
			Title:        season.Title,
			AirDate:      season.AirDate,
			PosterPath:   season.PosterURL,
		})
	}
	return &pluginv1.GetSeasonsResponse{Seasons: records}, nil
}

func (s *metadataServer) GetEpisodes(ctx context.Context, req *pluginv1.GetEpisodesRequest) (*pluginv1.GetEpisodesResponse, error) {
	episodes, err := s.client.GetEpisodes(ctx, provider.EpisodesRequest{
		SeriesProviderID: req.GetSeriesProviderId(),
		ProviderIDs:      stringMapFromStruct(req.GetProviderIds()),
		SeasonNumber:     int(req.GetSeasonNumber()),
		Language:         req.GetLanguage(),
	})
	if err != nil {
		return nil, lookupStatus(err)
	}
	if len(episodes) == 0 {
		return &pluginv1.GetEpisodesResponse{}, nil
	}

	records := make([]*pluginv1.EpisodeRecord, 0, len(episodes))
	for _, ep := range episodes {
		ids, err := stringStruct(map[string]string{"thesportsdb": ep.ProviderID})
		if err != nil {
			return nil, status.Errorf(codes.Internal, "encode episode provider ids: %v", err)
		}
		records = append(records, &pluginv1.EpisodeRecord{
			ProviderId:       ep.ProviderID,
			ProviderIds:      ids,
			SeasonNumber:     int32(ep.SeasonNumber),
			EpisodeNumber:    int32(ep.EpisodeNumber),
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

func (s *metadataServer) GetPersonDetail(context.Context, *pluginv1.GetPersonDetailRequest) (*pluginv1.GetPersonDetailResponse, error) {
	return &pluginv1.GetPersonDetailResponse{}, nil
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
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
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
		return err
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
	return provider.NewClient(provider.WithUserAgent(userAgent))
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
	return cfg.Normalize()
}

func metadataItemFromResult(result *provider.Result) (*pluginv1.MetadataItem, error) {
	ids, err := stringStruct(result.ProviderIDs)
	if err != nil {
		return nil, err
	}
	extra, err := metadataStruct(result)
	if err != nil {
		return nil, err
	}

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
		ProviderIds:      ids,
		ItemType:         result.ItemType,
		Title:            result.Title,
		OriginalTitle:    result.OriginalTitle,
		TitleAliases:     protoAliases(result.TitleAliases),
		TitleLanguage:    result.TitleLanguage,
		Overview:         result.Overview,
		OverviewLanguage: result.OverviewLanguage,
		Tagline:          result.Tagline,
		Year:             int32(result.Year),
		ReleaseDate:      result.ReleaseDate,
		FirstAirDate:     result.FirstAirDate,
		SeasonCount:      int32(result.SeasonCount),
		Genres:           result.Genres,
		Studios:          result.Studios,
		Countries:        result.Countries,
		OriginalLanguage: result.OriginalLanguage,
		Metadata:         extra,
		Videos:           videos,
		PosterPath:       result.PosterURL,
		BackdropPath:     result.BackdropURL,
		LogoPath:         result.LogoURL,
	}, nil
}

func metadataStruct(result *provider.Result) (*structpb.Struct, error) {
	fields := make(map[string]any)
	if len(result.Keywords) > 0 {
		kw := make([]any, len(result.Keywords))
		for i, k := range result.Keywords {
			kw[i] = k
		}
		fields["keywords"] = kw
	}
	if result.EpisodeLabels != "" {
		fields["episode_labels"] = result.EpisodeLabels
	}
	if len(fields) == 0 {
		return nil, nil
	}
	return structpb.NewStruct(fields)
}

func protoAliases(aliases []provider.TitleAlias) []*pluginv1.TitleAlias {
	if len(aliases) == 0 {
		return nil
	}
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

func stringStruct(value map[string]string) (*structpb.Struct, error) {
	if len(value) == 0 {
		return nil, nil
	}
	converted := make(map[string]any, len(value))
	for k, v := range value {
		if v == "" {
			continue
		}
		converted[k] = v
	}
	if len(converted) == 0 {
		return nil, nil
	}
	return structpb.NewStruct(converted)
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
