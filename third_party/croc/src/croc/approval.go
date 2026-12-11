package croc

func (c *Client) rejectApproval(err error, reason string) error {
	if !c.recordTransferError(err) {
		return err
	}
	if safeReason, ok := peerFileOperationMessage(err); ok {
		reason = safeReason
	}
	c.abortTransfer("%s", reason)
	return err
}
