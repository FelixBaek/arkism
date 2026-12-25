//go:build !linux && !windows

package memory

import "context"

func (s *Service) readArtifactFile(context.Context, string, Scope, string, string) (string, []byte, error) {
	return "", nil, ErrUnavailable
}

func (s *Service) persistTextArtifact(context.Context, string, CreateInput, Record, Decision, textArtifact) (Record, error) {
	return Record{}, ErrUnavailable
}

func (s *Service) erasePendingArtifacts(context.Context, string, Record, Decision, string) error {
	return ErrUnavailable
}

func (s *Service) CheckBlobStorage(context.Context) error {
	if s.BlobDirectory == "" {
		return nil
	}
	return ErrUnavailable
}

func (s *Service) CollectReleasedBlobs(context.Context, string, string) (string, error) {
	return "", nil
}
func (s *Service) CollectBlobGarbage(context.Context, string) (BlobGCResult, error) {
	return BlobGCResult{}, ErrUnavailable
}

func (s *Service) AdoptRestoredBlobs(context.Context, string) error           { return ErrUnavailable }
func (s *Service) PrepareRestoredBlobs(context.Context, string, string) error { return ErrUnavailable }
