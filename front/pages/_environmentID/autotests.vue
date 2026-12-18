<template>
  <div class="detail-tab">
    <b-alert v-if="errorText" variant="danger" show>{{ errorText }}</b-alert>
    <b-alert v-if="infoText" variant="info" show>{{ infoText }}</b-alert>
    <b-alert v-if="$fetchState.error" variant="danger" show>{{
      $fetchState.error.message
      }}</b-alert>
    <b-spinner v-else-if="$fetchState.pending || callIsLoading" variant="primary" />
    <div v-else>
      <div style="margin-bottom: 15px">
        <b-button style="margin-right: 10px" v-bind:key="index" v-for="(item, index) in this.data.Result.Actions"
          target="_blank" @click="startAutotest(item)">&nbsp;{{ item.Name
          }}</b-button>
        <b-button @click="showCustomDialog()">Custom autotest</b-button>
      </div>
      <b-card-group v-if="this.data.Result.LastPipelines" style="margin-bottom:15px">
        <b-card :title="getCardTitle(item)" v-bind:key="index" v-for="(item, index) in this.data.Result.LastPipelines">
          <b-card-text>
            <AllureScore v-if="item.Status === 'success'" :item="item" variant="large"
              showFailedTests="true" />
            <div v-else>In progress</div><br />
            <b-button style="margin-top:5px" size="sm" v-if="item.Status === 'success'" variant="outline-primary"
              target="_blank" :href="item.ResultURL">Open Report</b-button>
            <b-button style="margin-top:5px" size="sm" v-else variant="outline-primary" target="_blank"
              :href="item.PipelineURL">Open Pipeline</b-button>
          </b-card-text>
          <template #header>
            <small class="text-muted">&nbsp;{{ item.PipelineRelease }}</small>
          </template>
          <template #footer>
            <small class="text-muted" :title="item.PipelineCreated">{{ item.PipelineCreatedHuman }}&nbsp;ago</small>
          </template>
        </b-card>
      </b-card-group>
      <b-form-input v-model="dataFilter" autocomplete="off" placeholder="Type to Search" />
      <b-table style="margin-top:5px" striped hover :items="data.Result.Pipelines" :fields="dataFields"
        :filter="dataFilter">
        <template v-slot:cell(Score)="row">
          <AllureScore v-if="row.item.Status === 'success'" :item="row.item" />
        </template>
        <template v-slot:cell(Test)="row">
          {{ row.item.Test }}
          <b-button v-if="row.item.IsRerun" @click="showJSON(row.item.PipelineEnv)"
            class="badge rounded-pill bg-secondary" title="Rerun of failed tests">rerun</b-button>
          <b-button v-else-if="row.item.PipelineEnv?.CUSTOM_ACTION" @click="showJSON(row.item.PipelineEnv)"
            class="badge rounded-pill bg-primary" :title="JSON.stringify(row.item.PipelineEnv)">custom</b-button>
        </template>
        <template v-slot:cell(PipelineCreated)="row">
          <div :title="row.item.PipelineCreated">{{ row.item.PipelineCreatedHuman }}&nbsp;ago</div>
        </template>
        <template v-slot:cell(Actions)="row">
          <b-button size="sm" v-if="isInProgress(row.item.Status)" variant="danger" @click="stopAutotest(row.item)">Stop</b-button>
          <b-button size="sm" variant="outline-primary" target="_blank" :href="row.item.PipelineURL">Open
            Pipeline</b-button>&nbsp;
          <b-button size="sm" v-if="row.item.Status === 'success'" variant="outline-primary" target="_blank"
            :href="row.item.ResultURL">Open Report</b-button>
          <b-button size="sm" v-if="row.item.ProgressURL && row.item.Status === 'running'" variant="outline-primary"
            target="_blank" :href="row.item.ProgressURL">Progress</b-button>
        </template>
      </b-table>
      <b-button variant="light" title="Get more results" v-if="data.Result.HasMorePipelines"
        @click="getMoreResults()"><em class="bi bi-arrow-clockwise" /></b-button>
    </div>
    <b-modal centered id="bv-custom-dialog" @ok="createCustomRun()" title="Create custom run">
      <AutotestCustomAction ref="autotestCustomAction" v-if="this.data.Result?.CustomAction"
        :customAction="this.data.Result.CustomAction" />
    </b-modal>
    <b-modal id="bv-show-json-dialog" title="Custom report information" ok-only>
      <pre>{{ jsonObject }}</pre>
    </b-modal>
    <b-modal @ok="handleFailedTest" id="bv-show-failed-tests" size="xl" centered title="Rerun failed tests" ok-only
      ok-title="Create custom pipeline">
      <RerunFailedTests ref="rerunFailedTests" v-if="this.data.Result?.CustomAction"
        :customAction="this.data.Result.CustomAction" :params="this.failedTestParams" />
    </b-modal>
  </div>
</template>
<script>
export default {
  layout: "details",
  head() {
    return {
      title: this.pageTitle('Autotests', true)
    }
  },
  data() {
    return {
      data: {},
      size: 10,
      jsonObject: {},
      failedTestParams: {},
      dataFilter: null,
      dataFields: [
        { key: "PipelineID", label: "ID" },
        { key: "PipelineCreated", label: "Created" },
        { key: "PipelineDuration", label: "Duration" },
        { key: "Status", label: "Status" },
        { key: "Test", label: "Test" },
        { key: "PipelineRelease", label: "Release" },
        { key: "Score", label: "Score" },
        { key: "PipelineOwner", label: "Owner" },
        { key: "Actions", label: "Actions" },
      ],
    }
  },
  async fetch() {
    const params = new URLSearchParams({ size: this.size })
    const result = await fetch(`/api/${this.$route.params.environmentID}/autotests?${params}`);
    if (result.ok) {
      this.data = await result.json();
    } else {
      throw await this.responseError(result);
    }
  },
  methods: {
    // not finished pipelines, the same list as in the backend check that blocks a new start
    isInProgress(status) {
      return ["created", "waiting_for_resource", "preparing", "pending", "running", "scheduled"].includes(status)
    },
    startAutotest(item) {
      this.call('make-start-autotest', { Test: item.Test })
    },
    stopAutotest(item) {
      this.call('make-stop-autotest', { PipelineID: item.PipelineID })
    },
    getCardTitle(item) {
      return `${item.Test}`
    },
    getMoreResults() {
      this.size += 10;
      this.$router.app.refresh();
    },
    showCustomDialog() {
      this.$bvModal.show('bv-custom-dialog')
    },
    showJSON(obj) {
      this.jsonObject = obj
      this.$bvModal.show('bv-show-json-dialog')
    },
    handleFailedTest(bvModalEvent) {
      bvModalEvent.preventDefault()

      const args = this.$refs.rerunFailedTests.getArgs()

      if (!args) {
        return;
      }

      this.call('make-start-autotest-custom', args)
      this.$nextTick(() => {
        this.$bvModal.hide('bv-show-failed-tests')
      })
    },
    showFailedTestDialog(params) {
      this.failedTestParams = params
      this.$bvModal.show('bv-show-failed-tests')
    },
    createCustomRun() {
      this.call('make-start-autotest-custom', this.$refs.autotestCustomAction.getCustomActionInput())
    }
  }
}
</script>