package api

import (
	"errors"
	"log"
	"regexp"
	"strings"
	"time"
)

// eventDetailMax bounds what a sender's object key or topic can put on a trigger row, in characters.
const eventDetailMax = 300

// errTriggerOff answers an authenticated sender of a disabled trigger. It goes with a 409, which
// SNS does not retry.
var errTriggerOff = errors.New("This trigger is disabled. Enable it in Dagweave to start runs from it.")

const eventTriggerOff = "The trigger is disabled"

var (
	errBadBucket = errors.New("s3Bucket must be the bucket name only, such as my-data-bucket: " +
		"3 to 255 letters, numbers, dots, hyphens or underscores, with no s3://, ARN, slashes or spaces.")
	errBadTopic  = errors.New("snsTopicArn must be the topic's full ARN, such as arn:aws:sns:us-east-1:123456789012:my-topic.")
	errFIFOTopic = errors.New("snsTopicArn names a FIFO topic. SNS FIFO topics can't deliver to a web address, " +
		"so this trigger would never fire. Use a standard topic.")
	errS3FieldsNeedS3 = errors.New("s3Bucket, s3Prefix and s3Suffix only apply to s3 triggers")
	errTopicNeedsSNS  = errors.New("snsTopicArn only applies to sns and s3 triggers")
	errBucketRequired = errors.New("s3Bucket is required for an s3 trigger")
)

var (
	// Wide enough for the legacy us-east-1 names, which allow capitals and underscores.
	bucketName = regexp.MustCompile(`^[A-Za-z0-9._-]{3,255}$`)
	topicARN   = regexp.MustCompile(`^arn:aws(-[a-z]+)*:sns:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]{1,256}(\.fifo)?$`)
)

func validBucket(b string) error {
	if b == "" {
		return errBucketRequired
	}
	if !bucketName.MatchString(b) {
		return errBadBucket
	}
	return nil
}

func validTopicARN(a string) error {
	switch {
	case a == "":
		return errSNSUnboundTrigger
	case !topicARN.MatchString(a):
		return errBadTopic
	case strings.HasSuffix(a, ".fifo"):
		return errFIFOTopic
	}
	return nil
}

// eventValueMax bounds one sender or setting value inside a sentence, so the reason around it
// survives eventDetailMax. An S3 key alone can be 1024 characters.
const eventValueMax = 99

// clip drops the middle, because a prefix is about the start of a key and a suffix about its end.
func clip(s string) string {
	r := []rune(s)
	if len(r) <= eventValueMax {
		return s
	}
	half := (eventValueMax - 3) / 2
	return string(r[:half]) + "..." + string(r[len(r)-half:])
}

// sameTopicAccount reports whether two topic ARNs name one AWS account.
func sameTopicAccount(a, b string) bool {
	x, y := strings.Split(a, ":"), strings.Split(b, ":")
	return len(x) == 6 && len(y) == 6 && x[4] != "" && x[4] == y[4]
}

// eventDetail makes sender-supplied text storable: Postgres refuses NUL and broken UTF-8.
func eventDetail(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "?")
	if r := []rune(s); len(r) > eventDetailMax {
		return string(r[:eventDetailMax])
	}
	return s
}

// recordTriggerEvent is best-effort: a failed write must not fail or repeat the delivery.
func (s *Server) recordTriggerEvent(id, outcome, detail string) {
	if err := s.Triggers.RecordTriggerEvent(id, time.Now(), outcome, eventDetail(detail)); err != nil {
		log.Printf("trigger %s: record event: %v", id, err)
	}
}
