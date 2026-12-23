// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"memo/internal/download"
	"memo/internal/modelstore"
)

// downloadError words a failed download, import or question to Hugging Face for
// the person. The code is stable; the raw cause stays available to errors.As.
func (a *App) downloadError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	var known *WordedError
	if errors.As(err, &known) {
		return err
	}
	code, text := a.downloadErrorText(err)
	return &WordedError{code: code, cause: err, text: text}
}

func (a *App) downloadErrorText(err error) (code, text string) {
	var space *download.SpaceError
	var status *download.StatusError
	var network *download.NetworkError
	switch {
	case errors.As(err, &space):
		return "disk_full", fmt.Sprintf(a.t(
			"Diskte yeterli yer yok: %s boş yer gerekiyor, %s var. Yer aç ve devam et.",
			"There is not enough space on the disk: it needs %s free and has %s. Make room and continue."),
			sizeText(space.Need), sizeText(space.Free))
	case errors.Is(err, download.ErrChecksum):
		return "download_damaged", a.t(
			"İnen dosya bozuk çıktı ve silindi. Yeniden indir.",
			"The downloaded file was damaged and has been deleted. Download it again.")
	case errors.Is(err, download.ErrStalled):
		return "download_stalled", a.t(
			"Bağlantı durdu: bir süredir veri gelmiyor. İnternetini kontrol et; indirme kaldığı yerden devam eder.",
			"The connection went silent: no data has arrived for a while. Check your internet; the download continues where it stopped.")
	case errors.Is(err, modelstore.ErrInterrupted):
		return "download_interrupted", a.t(
			"İndirme yarım kaldı. Kaldığı yerden devam ettirebilirsin.",
			"The download was interrupted. You can continue it where it stopped.")
	case errors.Is(err, modelstore.ErrInFlight):
		return "download_running", a.t("Bu zaten indiriliyor.", "This is already being downloaded.")
	case errors.Is(err, modelstore.ErrMissingParts):
		return "model_parts_missing", a.t(
			"Bu model birkaç dosyadan oluşuyor ve hepsi yerinde değil. Bütün parçaları aynı klasöre koy.",
			"This model consists of several files and not all of them are there. Put all parts into the same folder.")
	case errors.Is(err, modelstore.ErrProjectorOnly):
		return "projector_only", a.t(
			"Bu dosya bir modelin görme eklentisi (mmproj), model değil. Aynı klasördeki model dosyasını seç; eklenti onunla birlikte gelir.",
			"This file is the vision add-on of a model (mmproj), not a model. Pick the model file in the same folder; the add-on comes along.")
	case errors.Is(err, modelstore.ErrNotAModel):
		return "not_a_model", a.t(
			"Bu bir GGUF model dosyası değil. Memo yalnızca .gguf modellerini çalıştırabilir.",
			"This is not a GGUF model file. Memo can only run .gguf models.")
	case errors.Is(err, modelstore.ErrTooLarge):
		return "model_too_large", a.t("Bu dosya çok büyük: en fazla 50 GB.", "This file is too large: 50 GB at most.")
	case errors.As(err, &status):
		switch status.Code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "download_not_allowed", a.t(
				"Bu modelin sahibi indirmek için Hugging Face hesabı ve onay istiyor. Başka bir model seç.",
				"The owner of this model asks for a Hugging Face account and an agreement before it can be downloaded. Pick another model.")
		case http.StatusNotFound:
			return "download_gone", a.t(
				"Bu dosya artık Hugging Face'te yok. Başka bir model seç.",
				"This file is no longer on Hugging Face. Pick another model.")
		}
		return "download_server", fmt.Sprintf(a.t(
			"Hugging Face şu an cevap vermiyor (hata %d). Biraz sonra tekrar dene.",
			"Hugging Face is not answering right now (error %d). Try again in a moment."), status.Code)
	case errors.As(err, &network):
		return "download_offline", a.t(
			"Bağlantı koptu ya da Hugging Face'e ulaşılamıyor. İnternetini kontrol et ve tekrar dene.",
			"The connection broke off or Hugging Face cannot be reached. Check your internet and try again.")
	}
	return "download_failed", fmt.Sprintf(a.t("Olmadı: %v", "It did not work: %v"), err)
}

// sizeText writes a number of bytes the way a person reads disk space.
func sizeText(bytes int64) string {
	if bytes >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
	}
	return fmt.Sprintf("%d MB", max(bytes, 0)>>20)
}
