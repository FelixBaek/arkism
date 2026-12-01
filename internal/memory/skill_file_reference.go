package memory

import (
	"context"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// SkillFileReference is an owner's comparison bookmark. It makes no claim about installation provenance.
type SkillFileReference struct {
	VersionID   string `json:"version_id" bson:"version_id"`
	ContentHash string `json:"content_hash" bson:"content_hash"`
	Location    string `json:"location" bson:"location"`
}

type SkillFileReferenceInput struct {
	Scope            Scope  `json:"scope"`
	ExpectedRevision int64  `json:"expected_revision"`
	VersionID        string `json:"version_id"`
	ContentHash      string `json:"content_hash"`
	Location         string `json:"location"` // Empty removes the bookmark.
}

func listedFileReference(skill, version Record) *SkillFileReference {
	ref := skill.SkillFileReference
	if ref == nil || !live(skill) || version.Analysis == nil || ref.VersionID != version.ID || ref.ContentHash != version.Analysis.ContentHash {
		return nil
	}
	return ref
}

func validSkillFileLocation(location string) bool {
	if len(location) > 2048 {
		return false
	}
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	path := strings.Split(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	if len(path) < 5 || !installRepoRE.MatchString("https://github.com/"+path[0]+"/"+path[1]) || path[1] == "." || path[1] == ".." || path[2] != "blob" || !installCommitRE.MatchString(path[3]) || path[len(path)-1] != "SKILL.md" {
		return false
	}
	return validSkillReferenceSegments(path[4:])
}

func validSkillReferenceSegments(segments []string) bool {
	for _, part := range segments {
		decoded, err := url.PathUnescape(part)
		if err != nil || decoded == "" || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

func (s *Service) SetSkillFileReference(ctx context.Context, token, id string, in SkillFileReferenceInput) (Record, error) {
	if !validScope(in.Scope) || in.ExpectedRevision < 1 || !crewHashRe.MatchString(in.ContentHash) || in.VersionID == "" || in.Location != "" && !validSkillFileLocation(in.Location) {
		return Record{}, ErrInvalid
	}
	actor, err := s.authorize(ctx, token, "apply:skills", in.Scope, id, "")
	if err != nil {
		return Record{}, err
	}
	if actor.Role != roleHuman {
		return Record{}, ErrDenied
	}
	var out Record
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		skill, err := tx.Get(ctx, colSkills, in.Scope, id)
		if err != nil {
			return err
		}
		if err := checkFileReferenceVersion(ctx, tx, skill, in); err != nil {
			return err
		}
		var next *SkillFileReference
		if in.Location != "" {
			next = &SkillFileReference{VersionID: in.VersionID, ContentHash: in.ContentHash, Location: in.Location}
		}
		prior := skill.SkillFileReference
		if prior == nil && next == nil || prior != nil && next != nil && *prior == *next {
			out = skill
			return nil
		}
		if skill.Revision != in.ExpectedRevision {
			return ErrConflict
		}
		skill.SkillFileReference = next
		skill.Revision++
		skill.UpdatedAt = time.Now().UTC()
		if err := tx.Replace(ctx, colSkills, skill, in.ExpectedRevision); err != nil {
			return err
		}
		out = skill
		return audit(ctx, tx, in.Scope, actor.PrincipalID, "comparison_reference:skills", id)
	})
	return out, err
}

func checkFileReferenceVersion(ctx context.Context, tx Tx, skill Record, in SkillFileReferenceInput) error {
	if !live(skill) || skill.ContentErased || skill.ActiveVersion != in.VersionID {
		return ErrConflict
	}
	version, err := tx.Get(ctx, colSkillVersions, in.Scope, in.VersionID)
	if err != nil {
		return err
	}
	if version.SkillID != skill.ID || version.ContentErased || version.Analysis == nil || version.Analysis.ContentHash != in.ContentHash {
		return ErrConflict
	}
	return checkActiveSkill(ctx, tx, version)
}
