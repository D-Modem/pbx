package store

import "context"

// SurveyVersion is the migration that adds the survey columns of the
// call records.
const SurveyVersion = 18

// SetSurvey writes the answers of a post-call survey to the call
// records of a call ID. It returns the count of rows that changed: 0
// when the record is not written yet.
//
//   - tenant: the tenant of the records.
//   - callID: the call ID of the channel.
//   - keys: the answers, for example "4" or "5,4,0".
//   - score: the mean of the answered keys times 100; nil for no
//     answer.
//   - member: the queue member that the survey scores.
func (s *Store) SetSurvey(ctx context.Context, tenant int64, callID, keys string, score any, member string) (int64, error) {
	d := s.Dialect
	q := "UPDATE " + d.Quote("pbx_cdr") + " SET " + d.Quote("survey") + " = ?, " + d.Quote("survey_score") + " = ?, " +
		d.Quote("survey_member") + " = ? WHERE " + d.Quote("tenant_id") + " = ? AND " + d.Quote("call_id") + " = ?"
	res, err := s.Exec(ctx, q, keys, score, nullText(member), tenant, callID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
