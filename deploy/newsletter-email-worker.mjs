// Bind to one Cloudflare Email Routing recipient. Set NEWSLETTER_ADDRESS and
// the same NEWSLETTER_INBOUND_TOKEN secret as on the Quick server.
export default {
  async email(message, env) {
    const address = env.NEWSLETTER_ADDRESS
    const token = env.NEWSLETTER_INBOUND_TOKEN
    if (!address || !token) throw new Error('Quick inbox is not configured')
    if (message.to.toLowerCase() !== address.toLowerCase()) {
      message.setReject('Unknown Quick recipient')
      return
    }
    if (message.rawSize > 2 * 1024 * 1024) {
      message.setReject('Quick accepts messages up to 2 MiB')
      return
    }
    const response = await fetch('https://urwhaturead.com/api/v1/newsletters/incoming', {
      method: 'POST',
      headers: {
        'Authorization': 'Bearer ' + token,
        'Content-Type': 'message/rfc822',
        'X-Quick-Mail-To': address,
      },
      body: message.raw,
      redirect: 'error',
    })
    if (response.status === 413 || response.status === 422) {
      message.setReject('Quick could not read the forwarded newsletter')
      return
    }
    if (!response.ok) throw new Error('Quick inbox temporarily unavailable')
  },
}
