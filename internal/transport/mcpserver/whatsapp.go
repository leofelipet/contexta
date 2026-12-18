package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/leofelipet/contexta/internal/activity"
	"github.com/leofelipet/contexta/internal/providers/whatsapp/uazapi"
	"github.com/leofelipet/contexta/internal/whatsappsend"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	whatsAppApproval    = "Requires the user's explicit approval of the recipient and the exact content before sending; any change requires approval again. "
	whatsAppRecipient   = "recipient: phone number in international format (e.g. 5511999999999), a <digits>@s.whatsapp.net JID, or a group JID ending in @g.us (find it with find_conversations); @lid and channels are rejected. "
	whatsAppMentionsDoc = "mentions (groups only): phone numbers to tag, or [\"all\"] to tag every member; include @<number> in the text for the tag to show highlighted. "
	whatsAppDestructive = "Destructive: delivers a message to external people and cannot be undone."

	downloadWhatsAppMediaDescription = "Download the file of one stored WhatsApp message (image, document, video, sticker or audio) and return its bytes as Base64 in content. Pass message_id, the Contexta message ID from get_messages or search_messages. " +
		"Read-only: does not mark the message as read. Files larger than 10 MiB are refused; the file is fetched live from UAZAPI, so old media may no longer be available."
	sendWhatsAppDescription = "Send one WhatsApp text message to one contact or group via UAZAPI. " + whatsAppApproval + whatsAppRecipient +
		"text: 1-4096 characters, sent exactly as given; {{placeholders}} are rejected. " + whatsAppMentionsDoc + whatsAppDestructive
	sendWhatsAppMediaDescription = "Send one WhatsApp file (document of any format, image, video or audio) to one contact or group via UAZAPI. " + whatsAppApproval + whatsAppRecipient +
		"Pass either url (public http(s) link that UAZAPI downloads) or content (Base64 file bytes, or a data: URL), not both. Local paths are not supported. content is limited to 10 MiB decoded. " +
		"doc_name: file name shown for documents. caption: optional text, same rules as send_whatsapp (not for audio). " +
		whatsAppMentionsDoc + whatsAppDestructive
	sendWhatsAppPixDescription = "Send WhatsApp's native PIX button (recipient sees the receiver name and key, and can pay or copy it) to one contact or group via UAZAPI. " + whatsAppApproval + whatsAppRecipient +
		"pix_type: CPF, CNPJ, PHONE, EMAIL or EVP (random key). pix_key is validated (CPF/CNPJ check digits, +55 phone, email, UUID) and normalized; show the user the normalized key returned. pix_name: receiver name shown. " +
		whatsAppDestructive
)

func (s *server) addWhatsAppTools(mcpServer *mcp.Server) {
	if s.whatsapp == nil {
		return
	}
	mcp.AddTool(mcpServer, openWorldReadTool("download_whatsapp_media", downloadWhatsAppMediaDescription), s.downloadWhatsAppMedia)
	mcp.AddTool(mcpServer, destructiveOpenWorldTool("send_whatsapp", sendWhatsAppDescription), s.sendWhatsApp)
	mcp.AddTool(mcpServer, destructiveOpenWorldTool("send_whatsapp_media", sendWhatsAppMediaDescription), s.sendWhatsAppMedia)
	mcp.AddTool(mcpServer, destructiveOpenWorldTool("send_whatsapp_pix", sendWhatsAppPixDescription), s.sendWhatsAppPix)
}

type sendWhatsAppInput struct {
	Recipient string   `json:"recipient" jsonschema:"Phone number in international format (e.g. 5511999999999), a <digits>@s.whatsapp.net JID, or a group JID ending in @g.us. @lid and channels are rejected."`
	Text      string   `json:"text" jsonschema:"Message text, 1-4096 characters, sent exactly as given. Text containing {{ is rejected."`
	Mentions  []string `json:"mentions,omitempty" jsonschema:"Groups only: phone numbers to tag, or [\"all\"] to tag every member."`
}

type sendWhatsAppMediaInput struct {
	Recipient string   `json:"recipient" jsonschema:"Phone number in international format, a <digits>@s.whatsapp.net JID, or a group JID ending in @g.us."`
	Type      string   `json:"type" jsonschema:"document (any file format), image, video or audio."`
	URL       string   `json:"url,omitempty" jsonschema:"Public http(s) link to the file; UAZAPI downloads it. Mutually exclusive with content."`
	Content   string   `json:"content,omitempty" jsonschema:"Base64-encoded file bytes, or a data: URL. Mutually exclusive with url. Do not pass a file path. At most 10 MiB decoded."`
	DocName   string   `json:"doc_name,omitempty" jsonschema:"File name shown to the recipient; documents only."`
	Caption   string   `json:"caption,omitempty" jsonschema:"Optional caption, up to 4096 characters, no {{. Not for audio."`
	Mentions  []string `json:"mentions,omitempty" jsonschema:"Groups only: phone numbers to tag, or [\"all\"] to tag every member."`
}

type sendWhatsAppPixInput struct {
	Recipient string `json:"recipient" jsonschema:"Phone number in international format, a <digits>@s.whatsapp.net JID, or a group JID ending in @g.us."`
	PixType   string `json:"pix_type" jsonschema:"CPF, CNPJ, PHONE, EMAIL or EVP (random key)."`
	PixKey    string `json:"pix_key" jsonschema:"The PIX key; punctuation in CPF, CNPJ and phone is accepted."`
	PixName   string `json:"pix_name,omitempty" jsonschema:"Receiver name shown on the button; UAZAPI defaults to Pix."`
}

type sendWhatsAppOutput struct {
	Sent         bool   `json:"sent"`
	RecipientJID string `json:"recipient_jid"`
	MessageID    string `json:"message_id,omitempty"`
	Status       string `json:"status,omitempty"`
	PixKey       string `json:"pix_key,omitempty"`
}

func (s *server) sendWhatsApp(ctx context.Context, _ *mcp.CallToolRequest, input sendWhatsAppInput) (*mcp.CallToolResult, sendWhatsAppOutput, error) {
	s.logAccess(ctx, "send_whatsapp")
	result, err := s.whatsapp.Send(ctx, input.Recipient, input.Text, input.Mentions)
	output, err := s.finishWhatsAppSend(ctx, "send_whatsapp", result, err, map[string]string{
		"text": input.Text, "mentions": strings.Join(input.Mentions, ","),
	})
	return nil, output, err
}

func (s *server) sendWhatsAppMedia(ctx context.Context, _ *mcp.CallToolRequest, input sendWhatsAppMediaInput) (*mcp.CallToolResult, sendWhatsAppOutput, error) {
	s.logAccess(ctx, "send_whatsapp_media")
	result, err := s.whatsapp.SendMedia(ctx, input.Recipient, whatsappsend.MediaParams{
		Type: input.Type, URL: input.URL, Content: input.Content, DocName: input.DocName, Caption: input.Caption, Mentions: input.Mentions,
	})
	metadata := map[string]string{
		"type": input.Type, "url": input.URL, "doc_name": input.DocName, "text": input.Caption, "mentions": strings.Join(input.Mentions, ","),
	}
	if result.MediaSHA256 != "" {
		metadata["content_bytes"] = strconv.Itoa(result.MediaBytes)
		metadata["content_sha256"] = result.MediaSHA256
	}
	output, err := s.finishWhatsAppSend(ctx, "send_whatsapp_media", result, err, metadata)
	return nil, output, err
}

func (s *server) sendWhatsAppPix(ctx context.Context, _ *mcp.CallToolRequest, input sendWhatsAppPixInput) (*mcp.CallToolResult, sendWhatsAppOutput, error) {
	s.logAccess(ctx, "send_whatsapp_pix")
	result, err := s.whatsapp.SendPix(ctx, input.Recipient, whatsappsend.PixParams{Type: input.PixType, Key: input.PixKey, Name: input.PixName})
	output, err := s.finishWhatsAppSend(ctx, "send_whatsapp_pix", result, err, map[string]string{
		"pix_type": input.PixType, "pix_key": input.PixKey, "pix_name": input.PixName, "normalized_pix_key": result.PixKey,
	})
	return nil, output, err
}

// finishWhatsAppSend records the audit trail and maps errors to what the MCP caller may see.
func (s *server) finishWhatsAppSend(ctx context.Context, operation string, result whatsappsend.Result, err error, metadata map[string]string) (sendWhatsAppOutput, error) {
	rejected := whatsappsend.IsRejection(err)
	s.recordWhatsAppSend(ctx, operation, result, metadata, err, rejected)
	if rejected {
		return sendWhatsAppOutput{}, err
	}
	if err != nil {
		s.logger.Error("mcp tool failed", "tool", operation, "error", err)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return sendWhatsAppOutput{}, err
		}
		return sendWhatsAppOutput{}, fmt.Errorf("whatsapp send failed: %s", sendErrorDetail(err))
	}
	return sendWhatsAppOutput{Sent: true, RecipientJID: result.RecipientJID, MessageID: result.MessageID, Status: result.Status, PixKey: result.PixKey}, nil
}

// sendErrorDetail exposes UAZAPI's status and message but not the request URL, which names the instance.
func sendErrorDetail(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return "UAZAPI request failed: " + urlErr.Err.Error()
	}
	return err.Error()
}

// recordWhatsAppSend keeps an audit trail of exactly what was sent or attempted.
func (s *server) recordWhatsAppSend(ctx context.Context, operation string, result whatsappsend.Result, metadata map[string]string, err error, rejected bool) {
	record := activity.Record{
		Category: "mcp", Level: "info", Operation: operation, Outcome: "sent",
		EntityType: "whatsapp_message", EntityID: result.MessageID,
	}
	metadata["recipient_jid"], metadata["message_id"], metadata["status"] = result.RecipientJID, result.MessageID, result.Status
	if err != nil {
		record.Level, record.Outcome = "error", "failed"
		if rejected {
			record.Level, record.Outcome = "warning", "rejected"
		}
		// Error strings come from validation or RemoteError/transport errors; the token is only sent as a header.
		metadata["error"] = err.Error()
	}
	record.Metadata, _ = json.Marshal(metadata)
	if recordErr := s.store.RecordActivity(ctx, record); recordErr != nil {
		s.logger.Error("activity recording failed", "category", "mcp", "operation", operation, "error", recordErr)
	}
}

// maxDownloadBytes keeps the Base64 reply within the MCP body limit.
const maxDownloadBytes = 10 << 20

type downloadWhatsAppMediaInput struct {
	MessageID string `json:"message_id" jsonschema:"Contexta message ID (from get_messages or search_messages), not the WhatsApp provider ID."`
}

type downloadWhatsAppMediaOutput struct {
	MIMEType string `json:"mime_type"`
	FileName string `json:"file_name,omitempty"`
	Size     int    `json:"size"`
	Content  string `json:"content" jsonschema:"Base64-encoded file bytes."`
}

func (s *server) downloadWhatsAppMedia(ctx context.Context, _ *mcp.CallToolRequest, input downloadWhatsAppMediaInput) (*mcp.CallToolResult, downloadWhatsAppMediaOutput, error) {
	s.logAccess(ctx, "download_whatsapp_media")
	message, err := s.store.GetMessage(ctx, input.MessageID)
	if err != nil {
		s.logError(ctx, "download_whatsapp_media", err)
		return nil, downloadWhatsAppMediaOutput{}, safeToolError(err)
	}
	if message.ProviderMessageID == "" {
		return nil, downloadWhatsAppMediaOutput{}, errors.New("message has no media")
	}
	media, err := s.whatsapp.Download(ctx, message.ProviderMessageID, maxDownloadBytes)
	if err != nil {
		s.logError(ctx, "download_whatsapp_media", err)
		if errors.Is(err, uazapi.ErrMediaTooLarge) {
			return nil, downloadWhatsAppMediaOutput{}, errors.New("media exceeds the 10 MiB limit")
		}
		return nil, downloadWhatsAppMediaOutput{}, errors.New("could not download media")
	}
	return nil, downloadWhatsAppMediaOutput{
		MIMEType: media.MIMEType, FileName: media.FileName, Size: len(media.Data),
		Content: base64.StdEncoding.EncodeToString(media.Data),
	}, nil
}
