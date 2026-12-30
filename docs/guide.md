# Using Harmony

[Home](../README.md) · [Run a server](server.md) · [Security](../SECURITY.md)

## Join and sign in

On an open server, follow the public signup link, check that spots are available and create your account. You will enter the shared lobby. Everyone on the server can see your name and profile. If registration is paused or full, existing members can still sign in. Only the owner can reopen paused registration.

On an invitation-only server, open the **full invitation link** from someone you know. Check the server address before you choose a display name and a unique password of at least 12 characters. Save that password in a password manager. Losing it can mean losing your chat history.

If the private server’s sign-in screen is already open, choose **Use an invite** and paste your link. If Harmony says the link belongs to a different server, confirm the address with the sender. Installing the app from a different address opens a separate community.

- To install the web app, choose **Install app** before signing in, **Settings → Install Harmony**, or your browser’s install menu. The app needs a connection.
- On Windows, the [optional desktop app](../windows/README.md) can switch communities. Choose **Add server**, paste the server address or full invite, then choose **Save & open**. Use **Servers** to return to a saved community.
- Keep the app open and unlocked to receive calls. **Settings → Lock Harmony** clears the active key from that page. Lock or close each open tab or app window separately. Unlock again after a refresh.

## Invite someone

On public servers, the owner can open **Manage signups**, choose **Copy signup link** or **Share**, and give the same link to everyone. The panel shows the current number of spots. Use **Pause signups** to close new registrations and **Resume signups** to reopen any remaining places. Removing someone leaves their spot used. Members of a public server cannot create personal invitations.

On private servers, choose **Invite a friend → Create & copy one link**. To invite several people, select the batch size and create the links. **Copy next link** picks a different link after each successful copy or share in that tab. **Copy all** places one link per line on the clipboard. If the browser blocks clipboard access, copy the selected text manually. A copied link still counts as pending until it is redeemed, canceled or expires.

Give each person a separate link in private. Anyone with an unused link can redeem it. Only the tab that created it can show it again, until you lock, reload or close that tab.

| Who sends the invite | Lifetime allowance |
| --- | ---: |
| Owner | 20 |
| Someone invited by the owner | 1 |
| Someone invited by a direct member | 0 |

**Pending** links reserve a slot. Cancel one or let it expire after 24 hours to free the slot. **Used** slots stay used even after a member is removed. An owner can remove someone through **Settings → Manage members**. This cancels that person’s pending invitations. Anyone they already invited keeps their own account.

## Messages and files

Use **New message** or **Ctrl+K** to start a DM. Choose **New group DM** and select two or three others for a group. The same participants reopen their existing group. Start a different group to change the roster.

Click the lock beside a contact’s name to compare safety numbers through another trusted channel. For a group, open the group name to verify each person. Repeat on a new device. If the app warns of a key change, verify the person independently before continuing.

Use the attachment control in a DM or group. You can pause and resume while the tab stays open. Each group permits one active upload at a time. Finishing, cancelling or 15 minutes of inactivity releases the group slot. If you close a tab mid-transfer, discard the unfinished upload in **Settings → Attachment storage**, then select the file again.

The limit is 16 GiB per file. Quotas and available space can lower it. A service worker verifies encrypted chunks during playback and download. Keep the chat unlocked. Large images and unsupported media formats appear as downloads. Only open files from people you trust.

Press **Ctrl+F** or **⌘F** in a DM or group to search text and filenames. Filter by sender or **Files**. Choose a result to jump to it. The unlocked tab builds an index as it fetches history. Your search terms stay on the device. Closing search, switching conversations or locking clears the index.

## Lobby and voice channels

**Server → Lobby** reaches all members listed in the shared space, including people who are offline. Posts can contain up to 4,000 characters. New members can read posts sent after they join. If the roster changes while you’re writing, review **Members** before sending again. Use DMs or groups for files.

Select **Voice 1** through **Voice 5** to join without ringing anyone. Each room has four seats. You can occupy one voice channel or group call at a time across your devices. Choose a different channel to move. **Leave call** releases your seat. Other members can see room rosters and who is presenting.

One person can share a screen across all five channels. Only their channel can watch. Each private group call has its own presenter slot. Stop sharing to hand over.

## Moderation and blocking

Use **Settings → Manage members** to manage voice permissions and bans as an administrator. Choose **Block** on a profile to stop direct contact. Blocked members can still read your posts in shared chats. [See all effects and reversal steps](0.4.md).

## Calls and screen sound

1. Use the phone button in a DM or **Join call** in a group. Grant microphone access when you want to speak. A purple outline indicates voice activity.
2. Choose the monitor button. Select a tab, window or display. For music, choose the playing tab and enable **Share tab audio** if the picker offers it. A whole-screen capture may include notifications and other voices.
3. Mute the microphone without muting the share. Listeners can adjust the shared sound separately. Stop the share when finished.

The app requests up to 1920 × 1080 at 60 fps one-to-one or 30 fps in a group or voice room. Shared sound targets 48 kHz stereo Opus at up to 256 kb/s per listener. Actual results depend on the source, browser, network and hardware. A mono source stays mono. Each viewer needs a separate stream from the presenter.

For sound without a picture, choose **Share audio only** and select a player tab with tab audio enabled. See [supported sources and restrictions](0.4.md#audio).

**RNNoise** is optional. Choose Standard, Strong or Maximum suppression in Settings. Stronger levels can quiet soft speech. Toggle it in **Settings** or beside mute. **Active** means the microphone filter is running on your device. **Fallback** means the call continues with the regular microphone. The filter leaves shared sound alone. The Windows app also has **Settings → Call animations** and **Ctrl+Shift+N** for the noise filter.

## Profile media

Use **Settings → Edit profile**. Select a picture and banner, adjust framing and choose **Save changes**. GIF, WebM, PNG, JPEG, WebP and AVIF are supported where the browser can decode them. Each side can be up to 4,096 pixels. Small previews keep the member list light.

**The crop only controls the display.** Members who can see your profile can receive the entire original, including metadata, embedded audio and areas outside the crop. Remove sensitive details first. New members may have to wait until you next unlock Harmony for access. Removing a file from the server cannot erase a copy someone already saved.
