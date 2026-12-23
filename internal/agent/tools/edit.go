package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type EditFileArgs struct {
	Path       string `json:"path"`
	OldString  string `json:"old_string,omitempty"`
	NewString  string `json:"new_string,omitempty"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
	StartLine  int    `json:"start_line,omitempty"`
	EndLine    int    `json:"end_line,omitempty"`
	NewContent string `json:"new_content,omitempty"`
}

// matchLineNumbers returns the 1-based line on which each occurrence of sub
// starts. Overlapping occurrences count: any of them makes the target unclear.
func matchLineNumbers(content, sub string) []int {
	var lines []int
	line, from := 1, 0
	for from <= len(content)-len(sub) {
		i := strings.Index(content[from:], sub)
		if i < 0 {
			break
		}
		line += strings.Count(content[from:from+i], "\n")
		lines = append(lines, line)
		if content[from+i] == '\n' {
			line++
		}
		from += i + 1
	}
	return lines
}

// describeLines lists line numbers for an error text, at most ten of them.
func describeLines(lines []int) string {
	const show = 10
	parts := make([]string, 0, show)
	for i, n := range lines {
		if i == show {
			return strings.Join(parts, ", ") + fmt.Sprintf(" and %d more", len(lines)-show)
		}
		parts = append(parts, strconv.Itoa(n))
	}
	return strings.Join(parts, ", ")
}

// applyEdit computes edit_file's result without writing anything, so the
// permission question and the edit itself always agree. where says what was
// changed ("line 12", "3 places").
func applyEdit(content string, args EditFileArgs) (updated, where string, err error) {
	if args.OldString != "" {
		matches := matchLineNumbers(content, args.OldString)
		if len(matches) == 0 {
			return "", "", fmt.Errorf("old_string not found in file")
		}
		if args.ReplaceAll {
			n := strings.Count(content, args.OldString)
			return strings.ReplaceAll(content, args.OldString, args.NewString), fmt.Sprintf("%d places", n), nil
		}
		if len(matches) > 1 {
			// Taking the first match would silently change the wrong place.
			return "", "", fmt.Errorf("old_string matches %d places (starting on lines %s); nothing was changed. Add surrounding lines to old_string until it matches only the place you mean, or set replace_all to true to change every one", len(matches), describeLines(matches))
		}
		return strings.Replace(content, args.OldString, args.NewString, 1),
			lineRange(matches[0], matches[0]+strings.Count(strings.TrimSuffix(args.NewString, "\n"), "\n")), nil
	}
	if args.StartLine > 0 && args.EndLine >= args.StartLine {
		lines := strings.Split(content, "\n")
		if args.StartLine > len(lines) {
			return "", "", fmt.Errorf("start_line %d is out of bounds (file has %d lines)", args.StartLine, len(lines))
		}
		end := min(args.EndLine, len(lines))

		var newLines []string
		newLines = append(newLines, lines[:args.StartLine-1]...)
		if args.NewContent != "" {
			newLines = append(newLines, args.NewContent)
		}
		newLines = append(newLines, lines[end:]...)
		return strings.Join(newLines, "\n"), lineRange(args.StartLine, end), nil
	}
	return "", "", fmt.Errorf("must provide either old_string or start_line/end_line")
}

func lineRange(from, to int) string {
	if to <= from {
		return fmt.Sprintf("line %d", from)
	}
	return fmt.Sprintf("lines %d-%d", from, to)
}

func EditFile(ctx context.Context, argsJSON json.RawMessage, basePath string, createBackup func(string) error) (string, error) {
	var args EditFileArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}

	fullPath, err := validatePath(args.Path, basePath)
	if err != nil {
		return "", err
	}

	content, err := os.ReadFile(fullPath)
	if err != nil {
		return "", fmt.Errorf("failed to read file: %w", err)
	}

	newFileContent, where, err := applyEdit(string(content), args)
	if err != nil {
		return "", err
	}

	if createBackup != nil {
		if err := createBackup(fullPath); err != nil {
			return "", fmt.Errorf("backup failed, aborting edit: %w", err)
		}
	}

	if err := os.WriteFile(fullPath, []byte(newFileContent), 0644); err != nil {
		return "", fmt.Errorf("write failed: %w", err)
	}

	return fmt.Sprintf("Successfully edited %s (%s)", args.Path, where), nil
}

// readForPreview reads the file a permission question is about.
func readForPreview(path, basePath string) (string, error) {
	fullPath, err := validatePath(path, basePath)
	if err != nil {
		return "", err
	}
	content, err := os.ReadFile(fullPath)
	if err != nil {
		return "", fmt.Errorf("failed to read file: %w", err)
	}
	return string(content), nil
}

func EditFilePreview(argsJSON json.RawMessage, basePath string) (string, error) {
	var args EditFileArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", err
	}
	content, err := readForPreview(args.Path, basePath)
	if err != nil {
		return "", err
	}
	updated, _, err := applyEdit(content, args)
	if err != nil {
		return "", err
	}
	return changePreview(args.Path, content, updated), nil
}

type InsertLineArgs struct {
	Path       string `json:"path"`
	LineNumber int    `json:"line_number"`
	Content    string `json:"content"`
}

func applyInsert(content string, args InsertLineArgs) string {
	lines := strings.Split(content, "\n")
	idx := min(max(args.LineNumber-1, 0), len(lines))

	var newLines []string
	newLines = append(newLines, lines[:idx]...)
	newLines = append(newLines, args.Content)
	newLines = append(newLines, lines[idx:]...)
	return strings.Join(newLines, "\n")
}

func InsertLine(ctx context.Context, argsJSON json.RawMessage, basePath string, createBackup func(string) error) (string, error) {
	var args InsertLineArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}

	fullPath, err := validatePath(args.Path, basePath)
	if err != nil {
		return "", err
	}

	content, err := os.ReadFile(fullPath)
	if err != nil {
		return "", fmt.Errorf("failed to read file: %w", err)
	}
	newFileContent := applyInsert(string(content), args)

	if createBackup != nil {
		if err := createBackup(fullPath); err != nil {
			return "", fmt.Errorf("backup failed, aborting insert: %w", err)
		}
	}

	if err := os.WriteFile(fullPath, []byte(newFileContent), 0644); err != nil {
		return "", fmt.Errorf("write failed: %w", err)
	}

	return fmt.Sprintf("Successfully inserted line %d in %s", args.LineNumber, args.Path), nil
}

func InsertLinePreview(argsJSON json.RawMessage, basePath string) (string, error) {
	var args InsertLineArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", err
	}

	content, err := readForPreview(args.Path, basePath)
	if err != nil {
		return "", err
	}
	return changePreview(args.Path, content, applyInsert(content, args)), nil
}

type DeleteLinesArgs struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

func applyDeleteLines(content string, args DeleteLinesArgs) (string, error) {
	lines := strings.Split(content, "\n")
	if args.StartLine < 1 || args.StartLine > len(lines) {
		return "", fmt.Errorf("start_line %d is out of bounds", args.StartLine)
	}
	if args.EndLine < args.StartLine {
		return "", fmt.Errorf("end_line %d is before start_line %d", args.EndLine, args.StartLine)
	}
	end := min(args.EndLine, len(lines))

	var newLines []string
	newLines = append(newLines, lines[:args.StartLine-1]...)
	newLines = append(newLines, lines[end:]...)
	return strings.Join(newLines, "\n"), nil
}

func DeleteLines(ctx context.Context, argsJSON json.RawMessage, basePath string, createBackup func(string) error) (string, error) {
	var args DeleteLinesArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}

	fullPath, err := validatePath(args.Path, basePath)
	if err != nil {
		return "", err
	}

	content, err := os.ReadFile(fullPath)
	if err != nil {
		return "", fmt.Errorf("failed to read file: %w", err)
	}
	newFileContent, err := applyDeleteLines(string(content), args)
	if err != nil {
		return "", err
	}

	if createBackup != nil {
		if err := createBackup(fullPath); err != nil {
			return "", fmt.Errorf("backup failed, aborting delete: %w", err)
		}
	}

	if err := os.WriteFile(fullPath, []byte(newFileContent), 0644); err != nil {
		return "", fmt.Errorf("write failed: %w", err)
	}

	return fmt.Sprintf("Successfully deleted lines %d-%d in %s", args.StartLine, args.EndLine, args.Path), nil
}

func DeleteLinesPreview(argsJSON json.RawMessage, basePath string) (string, error) {
	var args DeleteLinesArgs
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", err
	}
	content, err := readForPreview(args.Path, basePath)
	if err != nil {
		return "", err
	}
	updated, err := applyDeleteLines(content, args)
	if err != nil {
		return "", err
	}
	return changePreview(args.Path, content, updated), nil
}
