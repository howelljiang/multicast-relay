export default {
  metadata: {
    provider: "default",
    name: "Default IPTV Provider"
  },

  models: {
    operator: {
      areaCode: "430104000000",
      operator: "1",
      platform: "IPTV+",
      cp: "ZTE",
      perRecommend: "011",
      abt: "224|A;219|A;215|D;100|A",
      isIptvPlugin: "false",
      sOperatorId: "0",
      agemod: "0"
    },
    user: {
      userId: "",
      userToken: "",
      usergroup: "",
      userMac: "",
      uhdUser: "0",
      ctvUser: "1"
    },
    stb: {
      stbId: "",
      did: "",
      userMac: "",
      mod: "SY910",
      mf: "SHUYING",
      romVer: "VSY910CT431003",
      appVersion: "YYS.7.2.401.266.6.HNDXIPTV.0.0_Release",
      version: "YYS.7.2.401.266.6.HNDXIPTV.0.0_Release_ZTE_4K_YDS",
      support: "011000011111",
      verMod: "0",
      userAgent: "Dalvik/2.1.0 (Linux; U; Android 9; SY910 Build/PI)"
    },
    auth: {},
    endpoints: {
      epgBaseUrl: "http://10.255.9.200",
      liveBaseUrl: "http://10.255.9.240",
      aaaBaseUrl: "http://10.255.9.221",
      authBaseUrl: "http://10.255.9.243"
    },
    runtime: {}
  },

  _m(ctx, group, key, fallback) {
    const models = (ctx && ctx.models) || {}
    if (models[group] && models[group][key] !== undefined && models[group][key] !== "") {
      return String(models[group][key])
    }
    if (this.models[group] && this.models[group][key] !== undefined && this.models[group][key] !== "") {
      return String(this.models[group][key])
    }
    return fallback || ""
  },

  _baseHeaders(ctx) {
    return {
      "User-Agent": this._m(ctx, "stb", "userAgent", "Dalvik/2.1.0 (Linux; U; Android 9; SY910 Build/PI)"),
      "Connection": "Keep-Alive"
    }
  },

  _commonQuery(ctx) {
    const ttid = ctx && ctx.runtime && ctx.runtime.ttid ? String(ctx.runtime.ttid()) : String(Date.now())
    return {
      appVersion: this._m(ctx, "stb", "appVersion", "YYS.7.2.401.266.6.HNDXIPTV.0.0_Release"),
      agemod: this._m(ctx, "operator", "agemod", "0"),
      mod: this._m(ctx, "stb", "mod", "SY910"),
      uhdUser: this._m(ctx, "user", "uhdUser", "0"),
      isIptvPlugin: this._m(ctx, "operator", "isIptvPlugin", "false"),
      operator: this._m(ctx, "operator", "operator", "1"),
      platform: this._m(ctx, "operator", "platform", "IPTV+"),
      perRecommend: this._m(ctx, "operator", "perRecommend", "011"),
      stbId: this._m(ctx, "stb", "stbId", ""),
      mf: this._m(ctx, "stb", "mf", "SHUYING"),
      sOperatorId: this._m(ctx, "operator", "sOperatorId", "0"),
      romVer: this._m(ctx, "stb", "romVer", "VSY910CT431003"),
      cp: this._m(ctx, "operator", "cp", "ZTE"),
      ttid: ttid,
      version: this._m(ctx, "stb", "version", "YYS.7.2.401.266.6.HNDXIPTV.0.0_Release_ZTE_4K_YDS"),
      userId: this._m(ctx, "user", "userId", ""),
      areaCode: this._m(ctx, "operator", "areaCode", "430104000000"),
      abt: this._m(ctx, "operator", "abt", "224|A;219|A;215|D;100|A"),
      ctvUser: this._m(ctx, "user", "ctvUser", "1"),
      support: this._m(ctx, "stb", "support", "011000011111"),
      userMac: this._m(ctx, "stb", "userMac", this._m(ctx, "user", "userMac", "")),
      verMod: this._m(ctx, "stb", "verMod", "0")
    }
  },

  async init(ctx) {
  },

  async exit(ctx) {
  },

  async channels(ctx, input) {
    const epgBase = this._m(ctx, "endpoints", "epgBaseUrl", "http://10.255.9.200")
    const query = Object.assign(this._commonQuery(ctx), {
      playbillCopyright: "1",
      includeSubData: "0",
      videoType: "1",
      rootCategoryId: "",
      userToken: this._m(ctx, "user", "userToken", this._m(ctx, "auth", "userToken", "")),
      sortType: "weight",
      pf: "",
      usergroup: this._m(ctx, "user", "usergroup", "2a000213"),
      includePlaybill: "1",
      userIp: ""
    })
    const resp = await ctx.http.get(epgBase + "/IPTV_EPG/Channel/GetChannelsList", {
      query: query,
      headers: this._baseHeaders(ctx)
    })
    const body = (resp && resp.body) || {}
    const categories = {}
    const catList = body.categoryList || []
    for (let i = 0; i < catList.length; i++) {
      const cat = catList[i]
      if (!cat || !cat.categoryName) continue
      if (cat.categoryId) categories[cat.categoryId] = cat.categoryName
      if (cat.originalId) categories[cat.originalId] = cat.categoryName
    }
    const list = body.channelList || []
    const out = []
    for (let i = 0; i < list.length; i++) {
      const item = list[i]
      if (!item || !item.channelName) continue
      let group = item.categoryName || item.className || item.groupName || ""
      if (!group && item.categoryId) {
        const parts = String(item.categoryId).split(/[|,;]/).map(s => categories[s.trim()]).filter(Boolean)
        // Prefer specific category over "全部"
        const nonAll = parts.filter(p => p !== "全部")
        group = (nonAll.length ? nonAll[0] : parts[0]) || ""
      }
      out.push({
        id: String(item.channelId || ""),
        number: String(item.channelNumber || ""),
        name: String(item.channelName || ""),
        logo: String(item.logoImg || item.callsign || ""),
        group: group,
        url: String(item.playUrl || item.playUrlBak || ""),
        backupUrl: String(item.backupPlayUrl || ""),
        hasCatchup: String(item.isHaveRecord || "") === "1",
        raw: item
      })
    }
    return out
  },

  async channelSchedule(ctx, input) {
    const channelId = (input && (input.channelId || (input.channel && input.channel.id))) || ""
    const epgBase = this._m(ctx, "endpoints", "epgBaseUrl", "http://10.255.9.200")
    const query = Object.assign(this._commonQuery(ctx), {
      queryMode: "relative",
      channelId: channelId,
      isCopyRight: "2",
      beforeDay: String((input && input.beforeDay) || 7),
      afterDay: String((input && input.afterDay) || 3),
      pf: "",
      userIp: ""
    })
    const resp = await ctx.http.get(epgBase + "/IPTV_EPG/Channel/GetPlaybillsByChannelId", {
      query: query,
      headers: this._baseHeaders(ctx)
    })
    const body = (resp && resp.body) || {}
    const datas = body.datas || []
    const programs = []
    for (let d = 0; d < datas.length; d++) {
      const list = (datas[d] && datas[d].scheduleList) || []
      for (let i = 0; i < list.length; i++) {
        const item = list[i]
        if (!item || !item.name) continue
        const fullTime = parseInt(item.fullTime, 10)
        const duration = parseInt(item.duration, 10)
        if (!fullTime || !duration) continue
        const start = new Date(fullTime * 1000)
        const stop = new Date((fullTime + duration) * 1000)
        programs.push({
          id: String(item.id || ""),
          title: String(item.name || ""),
          description: String(item.explain || ""),
          start: start.toISOString(),
          stop: stop.toISOString(),
          canReplay: String(item.canReplay || "") === "1" && String(item.copyrightStatus || "1") !== "0",
          raw: item
        })
      }
    }
    return {
      channel: (input && input.channel) || { id: channelId, name: channelId },
      programs: programs
    }
  },

  async allSchedules(ctx, input) {
    const channels = await this.channels(ctx, input || {})
    const limit = input && input.limit > 0 ? input.limit : channels.length
    const schedules = []
    for (let i = 0; i < Math.min(limit, channels.length); i++) {
      const channel = channels[i]
      schedules.push(await this.channelSchedule(ctx, { channel: channel, channelId: channel.id, days: input && input.days }))
    }
    return schedules
  },

  async live(ctx, input) {
    const channel = (input && input.channel) || {}
    if (channel.url) {
      return {
        url: channel.url,
        headers: this._baseHeaders(ctx),
        transcode: false,
        raw: channel.raw || {}
      }
    }
    const channelId = (input && input.channelId) || channel.id || ""
    const liveBase = this._m(ctx, "endpoints", "liveBaseUrl", "http://10.255.9.240")
    const query = Object.assign(this._commonQuery(ctx), {
      auth: "1",
      city: "0",
      videoId: channelId,
      videoIndex: "1",
      programType: "1",
      videoType: "1",
      userToken: this._m(ctx, "user", "userToken", this._m(ctx, "auth", "userToken", "")),
      usergroup: this._m(ctx, "user", "usergroup", "2a000213")
    })
    const resp = await ctx.http.get(liveBase + "/iptv_epg/live/getLiveSource", {
      query: query,
      headers: this._baseHeaders(ctx)
    })
    const body = (resp && resp.body) || {}
    return {
      url: String(body.playAddress || ""),
      headers: this._baseHeaders(ctx),
      transcode: false,
      raw: body
    }
  },

  async replay(ctx, input) {
    const channelId = (input && (input.channelId || (input.channel && input.channel.id))) || ""
    if (!channelId) {
      throw new Error("channelId is required for replay")
    }
    let beginTime = (input && input.startTime) || ""
    let endTime = (input && input.endTime) || ""
    if ((!beginTime || !endTime) && input && input.latest) {
      const sched = await this.channelSchedule(ctx, { channelId: channelId })
      const nowMs = Date.now()
      const replayable = (sched.programs || []).filter(p => p.canReplay && Date.parse(p.stop) <= nowMs)
      if (replayable.length > 0) {
        const last = replayable[replayable.length - 1]
        beginTime = this._fmtLocalCompact(new Date(last.start))
        endTime = this._fmtLocalCompact(new Date(last.stop))
      }
    }
    if (!beginTime || !endTime) {
      throw new Error("startTime and endTime (YYYYMMDDHHMMSS) are required for replay")
    }
    const liveBase = this._m(ctx, "endpoints", "liveBaseUrl", "http://10.255.9.240")
    const query = Object.assign(this._commonQuery(ctx), {
      auth: "1",
      city: "0",
      videoId: channelId,
      videoIndex: "1",
      beginTime: String(beginTime),
      endTime: String(endTime),
      programType: "1",
      videoType: "1",
      userToken: this._m(ctx, "user", "userToken", this._m(ctx, "auth", "userToken", "")),
      usergroup: this._m(ctx, "user", "usergroup", "2a000213")
    })
    const resp = await ctx.http.get(liveBase + "/iptv_epg/live/getLiveSource", {
      query: query,
      headers: this._baseHeaders(ctx)
    })
    const body = (resp && resp.body) || {}
    const playAddr = String(body.playAddress || "")
    if (!playAddr) {
      throw new Error("empty playAddress from getLiveSource: " + JSON.stringify(body))
    }
    return {
      url: playAddr,
      headers: this._baseHeaders(ctx),
      transcode: false,
      raw: body
    }
  },

  _fmtLocalCompact(d) {
    const pad = n => (n < 10 ? "0" + n : String(n))
    return String(d.getFullYear()) +
      pad(d.getMonth() + 1) +
      pad(d.getDate()) +
      pad(d.getHours()) +
      pad(d.getMinutes()) +
      pad(d.getSeconds())
  },

  customApis: {
    async rawChannels(ctx, input) {
      const epgBase = this._m(ctx, "endpoints", "epgBaseUrl", "http://10.255.9.200")
      const query = Object.assign(this._commonQuery(ctx), {
        playbillCopyright: "1",
        includeSubData: "0",
        videoType: "1",
        rootCategoryId: "",
        userToken: this._m(ctx, "user", "userToken", this._m(ctx, "auth", "userToken", "")),
        sortType: "weight",
        pf: "",
        usergroup: this._m(ctx, "user", "usergroup", "2a000213"),
        includePlaybill: "1",
        userIp: ""
      })
      const resp = await ctx.http.get(epgBase + "/IPTV_EPG/Channel/GetChannelsList", {
        query: query,
        headers: this._baseHeaders(ctx)
      })
      return (resp && resp.body) || {}
    },

    async rawPlaybills(ctx, input) {
      const channelId = (input && input.channelId) || ""
      const epgBase = this._m(ctx, "endpoints", "epgBaseUrl", "http://10.255.9.200")
      const query = Object.assign(this._commonQuery(ctx), {
        queryMode: "relative",
        channelId: channelId,
        isCopyRight: "2",
        beforeDay: String((input && input.beforeDay) || 7),
        afterDay: String((input && input.afterDay) || 3),
        pf: "",
        userIp: ""
      })
      const resp = await ctx.http.get(epgBase + "/IPTV_EPG/Channel/GetPlaybillsByChannelId", {
        query: query,
        headers: this._baseHeaders(ctx)
      })
      return (resp && resp.body) || {}
    }
  }
}
